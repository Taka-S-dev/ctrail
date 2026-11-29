package search

// GNU Global 統合
//
// このファイルを削除し、handlers.go の gtags 分岐を除去するだけで
// GNU Global 機能を完全に取り外せます。

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"github.com/Taka-S-dev/ctrail/internal/proc"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// localBinDir は実行ファイルと同階層の bin/ ディレクトリを返す。
// ユーザーが global.exe / gtags.exe をここに置けば PATH 不要で動く。
func localBinDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "bin")
}

// GtagsInPath は gtags / global コマンドが利用可能か確認する。
// local bin/ フォルダを最優先で確認し、なければ PATH を検索する。
func GtagsInPath() bool {
	if d := localBinDir(); d != "" {
		if _, err := os.Stat(filepath.Join(d, "gtags.exe")); err == nil {
			return true
		}
		if _, err := os.Stat(filepath.Join(d, "global.exe")); err == nil {
			return true
		}
	}
	_, err := exec.LookPath("gtags")
	return err == nil
}

// GtagsIndexed は dir 配下に GTAGS ファイルが存在するか確認する。
func GtagsIndexed(dir string) bool {
	gtagsFile := filepath.Join(dir, "GTAGS")
	_, err := os.Stat(gtagsFile)
	return err == nil
}

// GtagsAvailable は GNU Global が使用可能か（インストール済み + インデックス済み）確認する。
func GtagsAvailable(dir string) bool {
	return GtagsInPath() && GtagsIndexed(dir)
}

// staleKey はルートの同一性で引く。大文字小文字だけが違うルートは、区別する
// ファイルシステムでは別のツリー（FileKey）。
func staleKey(dir string) string { return FileKey(dir) }

// IndexBuiltAt は dir にある索引ファイルの更新時刻を返す（無ければ零値）。
// stale 判定と違い stat 1回で済み、常に現在の値を反映する。
func IndexBuiltAt(dir, indexFile string) time.Time {
	info, err := os.Stat(filepath.Join(dir, indexFile))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// staleSkipDirs はサイズの大きい依存物・成果物ディレクトリ。
// gtags は元々これらを索引対象にしないので、stale 判定でも歩く必要がない。
// 索引に入るディレクトリは飛ばさない（gtags は build/ や vendor/ も索引にするので、そこを
// 飛ばすと、そこを編集しても古いと言えない）。隠しフォルダ（.history、.vs など）は索引に
// 入らないので、そこを数えると索引を作り直しても古いままになる
var staleSkipDirs = map[string]bool{
	"node_modules": true,
}

// gtagsSourcesNewerThanIndex は GTAGS より新しいソースが 1 件でもあるかを返す。
// 第 2 戻り値は索引が存在したか。
func gtagsSourcesNewerThanIndex(dir string) (newer, ok bool) {
	gtagsMtime, ok := GtagsIndexTime(dir)
	if !ok {
		return false, false
	}
	n, _ := sourcesNewerThan(dir, []time.Time{gtagsMtime})
	return n[0], true
}

// sourcesNewerThan は、時刻 times のそれぞれについて、それより新しいソースが 1 件でも
// あるかを返す。gtags と ctags の索引を 1 回の走査で確かめるため（走査は大きなツリーで
// 秒単位になる）。全部に新しいソースが見つかればそこで止める。
// 第 2 戻り値はツリーを読めたか（読めなければどれも分からない）。
func sourcesNewerThan(dir string, times []time.Time) ([]bool, bool) {
	newer := make([]bool, len(times))
	left := len(times)
	readable := true
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				readable = false
				return filepath.SkipAll
			}
			return nil
		}
		if d.IsDir() {
			if path != dir && (staleSkipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") || IsExcludedDir(path)) {
				return filepath.SkipDir
			}
			return nil
		}
		if !CountsForStaleness(path) {
			return nil
		}
		fi, ferr := d.Info()
		if ferr != nil {
			return nil
		}
		mt := fi.ModTime()
		for k, t := range times {
			if newer[k] || !mt.After(t) {
				continue
			}
			newer[k] = true
			left--
		}
		if left == 0 {
			return filepath.SkipAll
		}
		return nil
	})
	return newer, readable
}

// GtagsResetStale はインデックス更新後にstaleフラグをリセットする。
// インデックスが書き換わるため、定義・参照のキャッシュも破棄する。
func GtagsResetStale(dir string) {
	// 索引から作った控えは世代で捨てる（作り直しに失敗しても、途中まで書き換わって
	// いるかもしれないので進める）
	BumpIndexGen(dir)
	gtagsClearResultCaches()
	// プリロード済み定義表も古くなるので破棄し、対象環境なら作り直す
	_gtagsPreloadGen.Add(1)
	_gtagsDefsAll.Store(nil)
	_gtagsPreloadMu.Lock()
	preloadDir := _gtagsPreloadDir
	_gtagsPreloadMu.Unlock()
	if preloadDir != "" {
		maybePreloadDefsAsync(resolveGlobalBin(), preloadDir)
	}
}

// 定義・参照の結果キャッシュ。キーは "dir\x00word"。インデックス更新で全消し。
// 同じシンボルを続けて引いても（def の後に callers など）2 回目以降は即返る。
var (
	_gtagsDefCache  sync.Map // value: gtagsDefEntry
	_gtagsRefsCache sync.Map // value: gtagsRefsEntry
)

// 別のプロセスが索引を作り直したときは消す合図が来ないので、控えに索引の世代を
// 添え、世代が違えば使わない（indexgen.go）。「無かった」という控えも同じ。
type gtagsDefEntry struct {
	hits []DefHit
	gen  uint64
}

// 参照の結果は現在のファイルの中身から位置を取り直した後の姿で入っている。
// 外での編集や git の切り替えは知りようがないので、寿命を持たせて、
// 古い位置を無期限に返し続けないようにする。
const _gtagsRefsCacheTTL = 2 * time.Minute

type gtagsRefsEntry struct {
	hits     []DefHit
	storedAt time.Time
	gen      uint64
}

func gtagsCacheKey(dir, word string) string { return dir + "\x00" + word }

func gtagsClearResultCaches() {
	_gtagsDefCache.Range(func(k, _ any) bool { _gtagsDefCache.Delete(k); return true })
	_gtagsRefsCache.Range(func(k, _ any) bool { _gtagsRefsCache.Delete(k); return true })
}

// GtagsBuildIndex は dir で gtags を実行してインデックスを生成する。
// -v フラグで処理中のファイル名をサーバーコンソールにリアルタイム出力する。
func GtagsBuildIndex(ctx context.Context, dir string) error {
	// 作り直した索引は、印の見直しを待たずにすぐ新しい世代にする（失敗しても途中まで
	// 書き換わっているかもしれないので進める）
	defer BumpIndexGen(dir)
	cmd := proc.CommandContext(ctx, resolveGtagsBin(), "-v")
	cmd.Dir = dir

	// stderr に進捗ログが出る（例: "[  1%] parsing .../foo.c"）
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		if strings.Contains(dir, " ") || isNonASCII(dir) {
			return fmt.Errorf("gtags failed (ヒント: 日本語やスペースを含まないパスで試してください): %w", err)
		}
		return err
	}

	// 進捗を1行ずつコンソールに出力
	scanner := bufio.NewScanner(stderr)
	for scanner.Scan() {
		slog.Info("gtags", "line", scanner.Text())
	}

	if err := cmd.Wait(); err != nil {
		if strings.Contains(dir, " ") || isNonASCII(dir) {
			return fmt.Errorf("gtags failed (ヒント: 日本語やスペースを含まないパスで試してください): %w", err)
		}
		return err
	}
	return nil
}

func isNonASCII(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return true
		}
	}
	return false
}

// GtagsUpdateIndex は global -u で差分更新する。
func GtagsUpdateIndex(ctx context.Context, dir string) error {
	cmd := proc.CommandContext(ctx, resolveGlobalBin(), "-u")
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// englishEnv は文字化け防止のため LANG=C を追加した環境変数を返す。
// extra に同名の変数があれば os.Environ() 側の既存値は除去する
// （シェルで GTAGSDBPATH 等を設定されていた場合の重複を防ぐ）。
func englishEnv(extra ...string) []string {
	override := map[string]bool{"LANG": true, "LC_ALL": true}
	for _, e := range extra {
		if i := strings.Index(e, "="); i > 0 {
			override[e[:i]] = true
		}
	}
	env := os.Environ()
	filtered := make([]string, 0, len(env)+len(extra)+2)
	for _, e := range env {
		if i := strings.Index(e, "="); i > 0 && override[e[:i]] {
			continue
		}
		filtered = append(filtered, e)
	}
	filtered = append(filtered, "LANG=C", "LC_ALL=C")
	filtered = append(filtered, extra...)
	return filtered
}

// gtagsEnv は GTAGSDBPATH / GTAGSROOT を設定した環境変数を返す。
// パスは ToSlash しない: Cygwin ビルドの global.exe は Windows パス
// (バックスラッシュ) を受け付けるが、フォワードスラッシュだと検索が
// 空を返す症状が実機で確認されている。
func gtagsEnv(dir string) []string {
	return englishEnv("GTAGSDBPATH="+dir, "GTAGSROOT="+dir)
}

// 実行経路の記憶 (sticky transport)
//
// 直接起動の stdout が空になる環境 (EDR/DLP がプロセス起動ごとに未署名バイナリを
// 検査する環境では1起動あたり数秒かかる) で、毎回 直接→ファイル→bash と試すと
// 失敗確定の起動を2回余分に払う。一度成功した経路を記憶して以降はそこから入る。

const (
	_transportDirect int32 = iota // 既定: cmd.Output() が使える
	_transportFile                // ファイルリダイレクトのみ通る
	_transportBash                // bash 経由のみ通る
)

var (
	_globalTransport atomic.Int32
	// _transportVerified は記憶経路がこのプロセスで非空出力を返した実績。
	// 永続化ファイルから復元しただけの経路は false のままで、実績が付くまで
	// 空出力を「ヒットなし」と断定しない（環境が変わっている可能性があるため）。
	_transportVerified atomic.Bool
	_transportLoadOnce sync.Once
)

// _gtagsTransportStateFile は検出済み経路の永続化ファイル名（ユーザーのキャッシュフォルダの中）。
// 次回起動時の症状検出（EDR 環境ではプロセス起動数回分 = 十数秒）を省く。
const _gtagsTransportStateFile = "gtags-transport.txt"

func transportStatePath() string { return filepath.Join(userStateDir(), _gtagsTransportStateFile) }

// parseTransportState は永続化ファイルの中身を経路定数に変換する。
func parseTransportState(s string) (int32, bool) {
	switch strings.TrimSpace(s) {
	case "file":
		return _transportFile, true
	case "bash":
		return _transportBash, true
	}
	return _transportDirect, false
}

// loadPersistedTransport は前回起動で検出した経路を一度だけ読み込む。
// あくまでヒント: 実績（_transportVerified）が付くまでは、空出力で
// 全経路カスケードに戻る（runGlobalSticky 参照）。
func loadPersistedTransport() {
	_transportLoadOnce.Do(func() {
		data, err := os.ReadFile(transportStatePath())
		if err != nil {
			return
		}
		t, ok := parseTransportState(string(data))
		if !ok {
			return
		}
		// このプロセスで既に検出済みなら上書きしない
		if _globalTransport.CompareAndSwap(_transportDirect, t) {
			slog.Info("gtags-transport", "msg", "restored from previous run", "state", strings.TrimSpace(string(data)))
		}
	})
}

// persistTransport は検出した経路を保存する。direct はファイル削除で表す。
// 書き込めない場所（Program Files 等）では黙って諦める（毎回検出に戻るだけ）。
func persistTransport(t int32) {
	p := transportStatePath()
	switch t {
	case _transportFile:
		_ = os.WriteFile(p, []byte("file\n"), 0o644)
	case _transportBash:
		_ = os.WriteFile(p, []byte("bash\n"), 0o644)
	default:
		_ = os.Remove(p)
	}
}

// demoteTransportToDirect は記憶経路を破棄して全経路カスケードに戻す。
func demoteTransportToDirect(reason string) {
	_globalTransport.Store(_transportDirect)
	persistTransport(_transportDirect)
	slog.Info("gtags-transport", "msg", "transport reset to direct", "reason", reason)
}

// runGlobalSticky は記憶済みの成功経路で global を実行する。
// handled=false は「直接起動経路を使うべき」という意味（経路未記憶 or 経路不調）。
//
// 記憶経路が空を返した場合: このプロセスで非空出力の実績があればヒットなし。
// 実績がなければ（= 永続化からの復元直後）環境が変わった可能性があるので、
// 記憶を破棄して全経路カスケードへ戻す。カスケードが再発見した経路は
// recoverEmptyGlobalOutput 側で再び記憶・永続化される。
//
// 実績のある経路で global が失敗した（終了コードが 0 でも 1 でもない、取り消し）ときは
// err を返す。空の出力を「ヒットなし」と読ませない。
func runGlobalSticky(ctx context.Context, globalBin, dir, word, mode string) (out []byte, handled bool, err error) {
	loadPersistedTransport()
	t := _globalTransport.Load()
	if t == _transportDirect {
		return nil, false, nil
	}
	var o []byte
	var attempted bool
	if t == _transportFile {
		o, attempted, err = runGlobalToFile(ctx, globalBin, dir, word, mode)
	} else {
		o, attempted, err = runGlobalViaBash(ctx, globalBin, dir, word, mode)
	}
	if ctx.Err() != nil {
		return nil, true, ctx.Err()
	}
	if attempted {
		if err == nil && len(bytes.TrimSpace(o)) > 0 {
			_transportVerified.Store(true)
			return o, true, nil
		}
		if _transportVerified.Load() {
			if err != nil {
				return nil, true, err
			}
			return nil, true, nil // 実績のある経路で空 = 本当にヒットなし
		}
	}
	demoteTransportToDirect("persisted transport returned empty or unavailable")
	return nil, false, nil
}

// Cygwin bash フォールバック
//
// 同梱の Cygwin ビルド global.exe が native Windows プロセス(Go) が作成した
// pipe に書き込めず stdout が空になる症状への対策。
// Cygwin bash を経由して /tmp に出力させ、それを読み戻すことで回避する。
//
// bash が PATH に無い環境ではフォールバックを無効化し、従来通り cmd.Output()
// の結果（空かもしれない）をそのまま使う。Cygwin 必須化はしない。

var (
	_bashOnce          sync.Once
	_bashPath          string // Cygwin/MSYS bash.exe のフルパス、未検出なら ""
	_cygTmpWindowsPath string // POSIX側 /tmp の Windows パス、未検出なら ""
	_cygDrivePrefix    string // ドライブパス変換の POSIX プレフィックス ("/cygdrive/" か "/")
)

// knownBashLocations は PATH に無くても bash.exe が見つかりそうな既定インストール先。
// Git for Windows は既定で "Git\bin" を PATH に追加しない設定でインストールされることが
// 多く、その場合 exec.LookPath("bash") は失敗するが bash.exe 自体は存在する。
func knownBashLocations() []string {
	var candidates []string
	roots := []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		os.Getenv("ProgramW6432"),
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		candidates = append(candidates,
			filepath.Join(root, "Git", "bin", "bash.exe"),
			filepath.Join(root, "Git", "usr", "bin", "bash.exe"),
		)
	}
	return candidates
}

// initBashRun は bash の検出と /tmp の Windows パス取得を一度だけ実行する。
func initBashRun() {
	_bashOnce.Do(func() {
		p, err := exec.LookPath("bash")
		if err != nil {
			for _, cand := range knownBashLocations() {
				if fi, statErr := os.Stat(cand); statErr == nil && !fi.IsDir() {
					p = cand
					slog.Info("gtags-bash-fallback", "msg", "bash not in PATH, found via known install location", "path", p)
					break
				}
			}
			if p == "" {
				slog.Info("gtags-bash-fallback", "msg", "bash not found in PATH or known locations, fallback disabled")
				return
			}
		}
		out, err := proc.Command(p, "-c", "cygpath -w /tmp").Output()
		if err != nil {
			slog.Info("gtags-bash-fallback", "msg", "cygpath failed, fallback disabled", "err", err)
			return
		}
		// ドライブパスの POSIX 変換規則は実装によって違う:
		// Cygwin は "/cygdrive/c/..."、Git for Windows (MSYS2) は "/c/..." を使う。
		// 実際に cygpath -u で変換させて、どちらの形式かを実行時に確定する。
		prefix := "/cygdrive/"
		if uOut, uErr := proc.Command(p, "-c", `cygpath -u "C:\\"`).Output(); uErr == nil {
			if s := strings.TrimSpace(string(uOut)); strings.HasPrefix(s, "/cygdrive/") {
				prefix = "/cygdrive/"
			} else if len(s) >= 2 && s[0] == '/' {
				prefix = "/"
			}
		}
		_bashPath = p
		_cygTmpWindowsPath = strings.TrimSpace(string(out))
		_cygDrivePrefix = prefix
		slog.Info("gtags-bash-fallback", "msg", "ready", "bash", _bashPath, "tmp_win", _cygTmpWindowsPath, "drive_prefix", _cygDrivePrefix)
	})
}

// GtagsWarmupAsync は bash 検出と「直接起動で stdout が空になる」症状の検査を
// バックグラウンドで済ませる。症状検出時は recoverEmptyGlobalOutput 側で経路の
// 記憶と定義プリロードまで走るため、最初の問い合わせから速い経路に乗れる。
// 既定シンボルの -xd を試し、exit=0 なのに空 = パイプ症状（本当に無いなら exit=1）。
func GtagsWarmupAsync(dir string) {
	go func() {
		if !GtagsAvailable(dir) {
			return
		}
		initBashRun()
		loadPersistedTransport()
		if _globalTransport.Load() != _transportDirect {
			// 判定済み（前回起動の永続化含む）: プリロードだけ開始する。
			// 永続化が古かった場合は最初のルックアップが検出し直す。
			maybePreloadDefsAsync(resolveGlobalBin(), dir)
			return
		}
		globalBin := resolveGlobalBin()
		for _, w := range []string{"main", "init", "open", "close"} {
			cmd := proc.Command(globalBin, "-xd", w)
			cmd.Dir = dir
			cmd.Env = gtagsEnv(dir)
			out, err := cmd.Output()
			if err != nil {
				continue // exit=1 (シンボルなし) 等 → 次の語で判定
			}
			if len(bytes.TrimSpace(out)) > 0 {
				slog.Debug("gtags-warmup", "msg", "direct output healthy", "word", w)
				return
			}
			if recovered := recoverEmptyGlobalOutput(context.Background(), globalBin, dir, w, "-xd", "gtags-warmup"); recovered != nil {
				return
			}
		}
	}()
}

// windowsToCygwinPath は Windows パス (C:\foo\bar) を POSIX パスに変換する。
// initBashRun で確定した _cygDrivePrefix に従い、Cygwin なら
// "/cygdrive/c/foo/bar"、Git for Windows (MSYS2) なら "/c/foo/bar" になる。
// filepath.ToSlash はホスト OS の区切り文字にしか効かないため使わない
// （入力は常に Windows パスであり、Linux 上のテストでも同じ結果になるべき）。
func windowsToCygwinPath(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	prefix := _cygDrivePrefix
	if prefix == "" {
		prefix = "/cygdrive/" // 未確定時は Cygwin 形式を既定とする（従来動作を維持）
	}
	if len(p) >= 2 && p[1] == ':' {
		return prefix + strings.ToLower(p[0:1]) + p[2:]
	}
	return p
}

// shellQuote は bash 用にシングルクォートで囲む。
// 文字列内の ' を '\” で escape する標準テクニック。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runGlobalViaBash は global.exe を Cygwin bash 経由で実行し結果バイト列を返す。
// 戻り値の第2引数 attempted が true なら bash 経路を試みた（成功/失敗問わず）。
// false の場合は bash が無いので呼び出し側はフォールバック断念。
//
// mode は global の検索オプション (`-xd` 定義 / `-xr` 参照 等)。
//
// global が失敗した（終了コードが 0 でも 1 でもない、ctx の取り消し）ときは err を返す。
func runGlobalViaBash(ctx context.Context, globalBin, dir, word, mode string) (data []byte, attempted bool, err error) {
	initBashRun()
	if _bashPath == "" {
		return nil, false, nil
	}
	tmpName := fmt.Sprintf("ctrail-gtags-%d-%d.txt", os.Getpid(), time.Now().UnixNano())
	cygTmp := "/tmp/" + tmpName
	winTmp := filepath.Join(_cygTmpWindowsPath, tmpName)
	defer os.Remove(winTmp)

	globalCyg := windowsToCygwinPath(globalBin)
	// GTAGSDBPATH/GTAGSROOT は Windows パスのまま (Cygwin global は両方解釈する)。
	// global.exe の実行パスは Cygwin パス (/cygdrive/...) でなければ bash が認識しない。
	// 出力先は Cygwin パス (/tmp/...): bash の > リダイレクトは POSIX パス前提。
	cmdStr := fmt.Sprintf("GTAGSDBPATH=%s GTAGSROOT=%s %s %s %s > %s 2>/dev/null",
		shellQuote(dir), shellQuote(dir),
		shellQuote(globalCyg),
		mode,
		shellQuote(word),
		shellQuote(cygTmp))

	cmd := proc.CommandContext(ctx, _bashPath, "-c", cmdStr)
	// exit=1 は「ヒットなし」で正常。それ以外は失敗として返す（空の出力を「無い」と読ませない）
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, true, ctx.Err()
		}
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
			slog.Debug("gtags-bash-fallback exec", "err", err, "cmd", cmdStr)
			return nil, true, fmt.Errorf("global %s %s (through bash) failed: %w", mode, word, err)
		}
	}
	out, rerr := os.ReadFile(winTmp)
	if rerr != nil {
		// ファイル無し = 結果なし (global が "no results" で何も書かなかった等)
		return nil, true, nil
	}
	return out, true, nil
}

// runGlobalToFile は global.exe の stdout を実ファイルにリダイレクトして実行し結果を返す。
// attempted が false なのは一時ファイル作成に失敗したときだけ。
//
// Cygwin ビルドの global.exe は Go が cmd.Output() で作る匿名パイプに書き込めず stdout が
// 空になることがある（runGlobalViaBash と同症状）。通常のファイルハンドルになら書き込める
// ため、Cygwin/Git bash が無い環境でも回避できる。bash 経由より優先して試す。
//
// global が失敗した（終了コードが 0 でも 1 でもない、ctx の取り消し）ときは err を返す。
func runGlobalToFile(ctx context.Context, globalBin, dir, word, mode string) (data []byte, attempted bool, err error) {
	f, err := os.CreateTemp("", "ctrail-gtags-*.txt")
	if err != nil {
		return nil, false, nil
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)

	cmd := proc.CommandContext(ctx, globalBin, mode, word)
	cmd.Dir = dir
	cmd.Env = gtagsEnv(dir)
	cmd.Stdout = f
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	f.Close()
	if runErr != nil {
		if ctx.Err() != nil {
			return nil, true, ctx.Err()
		}
		// exit=1 は「ヒットなし」で正常。それ以外は失敗として返す
		if ee, ok := runErr.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
			msg := strings.TrimSpace(stderr.String())
			slog.Debug("gtags-file-fallback exec", "err", runErr, "stderr", msg)
			if msg != "" {
				return nil, true, fmt.Errorf("global %s %s failed: %w: %s", mode, word, runErr, msg)
			}
			return nil, true, fmt.Errorf("global %s %s failed: %w", mode, word, runErr)
		}
	}
	out, rerr := os.ReadFile(tmpName)
	if rerr != nil {
		return nil, true, nil
	}
	return out, true, nil
}

// recoverEmptyGlobalOutput は cmd.Output() が空（Cygwin パイプ症状）だったときの再取得を
// 一手にまとめる。実ファイルリダイレクト→bash の順で試し、得られた非空の出力を返す。
// どちらでも回収できなければ nil（＝本当に結果なし）。logTag は呼び出し元の識別用。
// 直接の起動が成功（終了コード 0）した後の取り直しなので、取り直しの失敗は返さない。
func recoverEmptyGlobalOutput(ctx context.Context, globalBin, dir, word, mode, logTag string) []byte {
	if fileOut, attempted, err := runGlobalToFile(ctx, globalBin, dir, word, mode); err == nil && attempted && len(bytes.TrimSpace(fileOut)) > 0 {
		_globalTransport.Store(_transportFile)
		_transportVerified.Store(true)
		persistTransport(_transportFile)
		maybePreloadDefsAsync(globalBin, dir)
		slog.Info(logTag, "msg", "file-redirect fallback succeeded", "word", word, "bytes", len(fileOut))
		return fileOut
	}
	if bashOut, attempted, err := runGlobalViaBash(ctx, globalBin, dir, word, mode); err == nil && attempted && len(bytes.TrimSpace(bashOut)) > 0 {
		_globalTransport.Store(_transportBash)
		_transportVerified.Store(true)
		persistTransport(_transportBash)
		maybePreloadDefsAsync(globalBin, dir)
		slog.Info(logTag, "msg", "bash fallback succeeded", "word", word, "bytes", len(bashOut))
		return bashOut
	}
	return nil
}

// 定義テーブルの一括プリロード
//
// 直接起動が使えない環境ではプロセス起動1回ごとに EDR の検査コスト（数秒）が
// 乗るため、全定義を1回のダンプ (global -xd ".*") でメモリに載せ、以降の
// 定義の問い合わせをプロセス起動なしで返す。直接起動が健全な環境では起動コストが
// 数十msなので、メモリを消費してまでプリロードしない。

// _gtagsPreloadMaxBytes を超えるダンプはプリロードを断念する（メモリ保護）。
const _gtagsPreloadMaxBytes = 256 << 20

type gtagsDefsSnapshot struct {
	dir  string
	gen  uint64 // ダンプを始める前に見た索引の世代
	defs map[string][]DefHit
}

// preloadedDefs は dir の全定義の表が世代 gen のものなら返す（違えば nil）。
// 外で索引を作り直したら、表は古い世代のものになって使われない。
func preloadedDefs(dir string, gen uint64) *gtagsDefsSnapshot {
	if snap := _gtagsDefsAll.Load(); snap != nil && snap.dir == dir && snap.gen == gen {
		return snap
	}
	return nil
}

var (
	_gtagsDefsAll        atomic.Pointer[gtagsDefsSnapshot]
	_gtagsPreloadGen     atomic.Int64 // インデックス世代。再生成のたびに +1
	_gtagsPreloadMu      sync.Mutex
	_gtagsPreloadRunning bool
	_gtagsPreloadDir     string // インデックス更新後の再プリロード用に対象 dir を覚える
)

// GtagsDefsPreloaded は dir の全定義プリロードが有効かを返す。
// true のとき「定義なし」はインデックス全体に対する確定情報なので、
// 呼び出し側は rg 全域スキャン等の保険を省略してよい。
func GtagsDefsPreloaded(dir string) bool {
	return preloadedDefs(dir, IndexGen(dir)) != nil
}

// GtagsQueriesDirect は global を直接起動して索引を引けているかを返す。
// 直接起動が効いていれば1問い合わせが数十msで返るので、空の結果はその場で
// 「索引に無い」と読める。迂回経路（ファイル出力・bash 経由）は結果が
// 欠けることがあり、そこまでの確度は無い。
func GtagsQueriesDirect() bool {
	return _globalTransport.Load() == _transportDirect
}

// maybePreloadDefsAsync は直接起動が使えない環境でのみ、バックグラウンドで
// 全定義をプリロードする。ロード済み・実行中なら何もしない。
func maybePreloadDefsAsync(globalBin, dir string) {
	if _globalTransport.Load() == _transportDirect {
		return
	}
	preloadDefsAsync(globalBin, dir)
}

func preloadDefsAsync(globalBin, dir string) {
	if preloadedDefs(dir, IndexGen(dir)) != nil {
		return
	}
	_gtagsPreloadMu.Lock()
	if _gtagsPreloadRunning {
		_gtagsPreloadMu.Unlock()
		return
	}
	_gtagsPreloadRunning = true
	_gtagsPreloadDir = dir
	_gtagsPreloadMu.Unlock()

	go func() {
		gen := _gtagsPreloadGen.Load()
		// 外で作り直されたときにも気づけるよう、印をその場で見てから始める
		idxGen := IndexGenNow(dir)
		retry := false
		defer func() {
			_gtagsPreloadMu.Lock()
			_gtagsPreloadRunning = false
			_gtagsPreloadMu.Unlock()
			if retry {
				maybePreloadDefsAsync(globalBin, dir)
			}
		}()

		t0 := time.Now()
		out, handled, _ := runGlobalSticky(context.Background(), globalBin, dir, ".*", "-xd")
		if !handled && _globalTransport.Load() == _transportDirect {
			// 直接起動が効く環境: そのまま起動する
			cmd := proc.Command(globalBin, "-xd", ".*")
			cmd.Dir = dir
			if o, err := cmd.Output(); err == nil {
				out, handled = o, true
			}
		}
		if !handled || len(bytes.TrimSpace(out)) == 0 {
			slog.Info("gtags-preload", "msg", "dump empty, preload skipped", "dir", dir)
			return
		}
		if len(out) > _gtagsPreloadMaxBytes {
			slog.Info("gtags-preload", "msg", "dump too large, preload skipped", "bytes", len(out))
			return
		}
		defs := gtagsParseAllDefs(out, dir)
		if len(defs) == 0 {
			return
		}
		// ダンプ中にインデックスが再生成されていたら古いデータなので捨てて撮り直す
		if _gtagsPreloadGen.Load() != gen || IndexGenNow(dir) != idxGen {
			slog.Debug("gtags-preload", "msg", "index changed during preload, retrying")
			retry = true
			return
		}
		_gtagsDefsAll.Store(&gtagsDefsSnapshot{dir: dir, gen: idxGen, defs: defs})
		slog.Info("gtags-preload", "msg", "ready", "dir", dir, "symbols", len(defs), "bytes", len(out), "elapsed", time.Since(t0))
	}()
}

// gtagsParseAllDefs は global -xd ".*" の全定義ダンプを symbol → DefHit 群に変換する。
func gtagsParseAllDefs(out []byte, dir string) map[string][]DefHit {
	defs := make(map[string][]DefHit)
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 {
			continue
		}
		lineNum, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		// 索引の欄は信用しない: UNC・ツリーの外は捨てる（tagsFilePath を参照）
		file, ok := tagsFilePath(dir, fields[2])
		if !ok {
			continue
		}
		defs[fields[0]] = append(defs[fields[0]], DefHit{
			File: file,
			Line: lineNum,
			Text: strings.TrimSpace(strings.Join(fields[3:], " ")),
			Kind: "func",
		})
	}
	return defs
}

// gtagsParseOutput は global -x の出力をパースして DefHit のスライスを返す。
// 出力フォーマット: "symbol  linenum  filepath  content"
// dir を渡すと相対パスを絶対パスに変換する。
func gtagsParseOutput(out []byte, kind, dir string) []DefHit {
	var results []DefHit
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		// global -x の行テキストは索引ではなく現在のファイルから読み直される。
		// 索引が古くてずれた先が空行だと4列目ごと消えるので、そこで捨てると
		// 参照が1件まるごと失われる。参照はこの後ファイルを走査して位置を
		// 取り直すため行テキストは要らない。定義は行テキストを着地点の手掛かりに
		// 使うので、無い場合は捨てて ripgrep に任せる方が正しい位置に着く。
		if len(fields) < 4 && kind != "ref" {
			continue
		}
		lineNum, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		// 索引の欄は信用しない: UNC・ツリーの外は捨てる（tagsFilePath を参照）。
		// dir が空なら相対のまま返す（抜けない相対パスだけを通す）
		file, ok := tagsFilePath(dir, fields[2])
		if !ok {
			continue
		}
		text := ""
		if len(fields) > 3 {
			text = strings.Join(fields[3:], " ")
		}
		results = append(results, DefHit{
			File: file,
			Line: lineNum,
			Text: strings.TrimSpace(text),
			Kind: kind,
		})
	}
	return results
}

// GtagsFindDefinitions は GNU Global で word の定義を検索する。
// 宣言(.h)と実装(.c/.cpp)が両方ヒットした場合は実装を優先する。
// 結果は (dir,word) でキャッシュされ、インデックス更新まで保持される。
func GtagsFindDefinitions(ctx context.Context, word, dir string) ([]DefHit, error) {
	hits, err := gtagsFindDefinitionsRaw(ctx, word, dir)
	return dropExcludedHits(hits), err
}

func gtagsFindDefinitionsRaw(ctx context.Context, word, dir string) ([]DefHit, error) {
	cacheKey := gtagsCacheKey(dir, word)
	// 世代は引く前に読む。引いている間に索引が変わったら、控えは古い世代のものに
	// なり、次に使われない
	gen := IndexGen(dir)
	if v, ok := _gtagsDefCache.Load(cacheKey); ok {
		if e := v.(gtagsDefEntry); e.gen == gen {
			return e.hits, nil
		}
		_gtagsDefCache.Delete(cacheKey)
	}

	// パース→分類→定義優先→キャッシュの共通後段
	finish := func(rawHits []DefHit) []DefHit {
		for i := range rawHits {
			rawHits[i].Kind = classifyLineKind(rawHits[i].Text)
		}
		// 定義の選り分けはファイルを開くので、ツリーの外を指す欄（GTAGS もクローンに
		// 入っていれば信用できない）を先に落とす
		hits := preferDefinitionHits(dropIndexedHitsOutside(dir, rawHits))
		slog.Debug("gtags-find", "hits", len(hits))
		for i, h := range hits {
			slog.Debug("gtags-find hit", "i", i, "file", h.File, "line", h.Line, "text", h.Text)
		}
		_gtagsDefCache.Store(cacheKey, gtagsDefEntry{hits: hits, gen: gen})
		return hits
	}

	globalBin := resolveGlobalBin()

	// プリロード済みならプロセス起動なしで即答（見つからないことも確定できる）
	if snap := preloadedDefs(dir, gen); snap != nil {
		raw := snap.defs[word]
		// snapshot は全ルックアップで共有しているので複製してから書き換える
		cp := make([]DefHit, len(raw))
		copy(cp, raw)
		return finish(cp), nil
	}

	// 成功実績のある経路が記憶されていれば、失敗確定の直接起動を飛ばす
	if out, handled, err := runGlobalSticky(ctx, globalBin, dir, word, "-xd"); handled {
		if err != nil {
			return nil, err // 失敗を「無い」として控えない
		}
		maybePreloadDefsAsync(globalBin, dir)
		return finish(gtagsParseOutput(out, "func", dir)), nil
	}

	// 問い合わせの ctx で起動する。壊れた DB や遅い I/O では global も速いとは限らず、
	// 切り離すとキャンセル後もプロセスが残る。キャンセルはエラーで返し、
	// 「無い」としてキャッシュしない
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := proc.CommandContext(ctx, globalBin, "-xd", word)
	cmd.Dir = dir
	cmd.Env = gtagsEnv(dir)
	if devNull, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = devNull
		defer devNull.Close()
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	slog.Debug("gtags-find", "word", word, "bin", globalBin, "dir", dir,
		"cmd", strings.Join(cmd.Args, " "),
		"env_gtagsdbpath", "GTAGSDBPATH="+dir,
		"env_gtagsroot", "GTAGSROOT="+dir)

	// DBファイルの存在確認
	for _, name := range []string{"GTAGS", "GRTAGS", "GPATH"} {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil {
			slog.Debug("gtags-find db", "file", name, "size", fi.Size())
		} else {
			slog.Debug("gtags-find db", "file", name, "status", "missing")
		}
	}

	t0 := time.Now()
	out, err := cmd.Output()
	elapsed := time.Since(t0)
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		}
	}
	slog.Debug("gtags-find result",
		"exit", exitCode,
		"elapsed", elapsed,
		"stdout", strings.TrimSpace(string(out)),
		"stderr", strings.TrimSpace(stderr.String()),
		"err", err)

	// Cygwin global.exe が native Windows pipe に書けず stdout が空のことがある。
	// exit=0 かつ stdout が空 = この症状の可能性 → bash 経由で再実行を試みる。
	if err == nil && len(bytes.TrimSpace(out)) == 0 {
		if recovered := recoverEmptyGlobalOutput(ctx, globalBin, dir, word, "-xd", "gtags-find"); recovered != nil {
			out = recovered
		}
	}

	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if exitCode == 1 {
			slog.Debug("gtags-find", "msg", "exit=1 not found (normal)")
			_gtagsDefCache.Store(cacheKey, gtagsDefEntry{gen: gen})
			return nil, nil
		}
		return nil, err
	}
	return finish(gtagsParseOutput(out, "func", dir)), nil
}

// 起動するバイナリの場所の控え。定義・呼び先の解決は複数の goroutine から同時に
// 引くので、ロックの下で 1 回だけ探す。
var (
	_binMu           sync.Mutex
	_globalBinCache  string
	_globalBinSource string // "bin" / "scoop" / "msys" / "path" / ""
	_gtagsBinCache   string
)

// resolveGlobalBin は実際に動作する global.exe のパスを返す。結果をキャッシュする。
func resolveGlobalBin() string {
	_binMu.Lock()
	defer _binMu.Unlock()
	if _globalBinCache == "" {
		_globalBinCache, _globalBinSource = resolveGlobalBinOnce()
	}
	return _globalBinCache
}

// resolveGtagsBin は実際に動作する gtags.exe のパスを返す。結果をキャッシュする。
// local bin/ → PATH の順で探す。
func resolveGtagsBin() string {
	_binMu.Lock()
	defer _binMu.Unlock()
	if _gtagsBinCache == "" {
		_gtagsBinCache = resolveGtagsBinOnce()
	}
	return _gtagsBinCache
}

func resolveGtagsBinOnce() string {
	// 1. 実行ファイルの隣の bin/ を最優先
	if d := localBinDir(); d != "" {
		p := filepath.Join(d, "gtags.exe")
		if fi, err := os.Stat(p); err == nil {
			slog.Debug("gtags-resolve", "found", "local bin", "path", p, "size", fi.Size())
			return p
		}
	}
	// 2. PATH
	if p, err := exec.LookPath("gtags"); err == nil {
		slog.Debug("gtags-resolve", "found", "PATH", "path", p)
		return p
	}
	slog.Debug("gtags-resolve", "gtags.exe", "not found, falling back to 'gtags'")
	return "gtags"
}

func resolveGlobalBinOnce() (string, string) {
	slog.Debug("gtags-resolve", "msg", "searching global.exe",
		"SCOOP", os.Getenv("SCOOP"), "USERPROFILE", os.Getenv("USERPROFILE"))

	// 0. 実行ファイルの隣の bin/ を最優先（PATH 不要・shim 非依存）
	if d := localBinDir(); d != "" {
		p := filepath.Join(d, "global.exe")
		if fi, err := os.Stat(p); err == nil {
			slog.Debug("gtags-resolve", "found", "local bin", "path", p, "size", fi.Size())
			return p, "bin"
		}
		slog.Debug("gtags-resolve", "local bin", "not found", "dir", d)
	}

	scoopAppsDir := ""
	if s := os.Getenv("SCOOP"); s != "" {
		scoopAppsDir = filepath.Join(s, "apps")
	} else if up := os.Getenv("USERPROFILE"); up != "" {
		scoopAppsDir = filepath.Join(up, "scoop", "apps")
	}

	if scoopAppsDir != "" {
		entries, err := os.ReadDir(scoopAppsDir)
		if err != nil {
			slog.Debug("gtags-resolve", "scoop ReadDir error", err)
		} else {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				p := filepath.Join(scoopAppsDir, e.Name(), "current", "global.exe")
				if fi, err := os.Stat(p); err == nil {
					slog.Debug("gtags-resolve", "found", "scoop", "path", p, "size", fi.Size())
					return p, "scoop"
				}
			}
			slog.Debug("gtags-resolve", "scoop", "global.exe not found")
		}
	}

	for _, base := range []string{`C:\msys64`, `C:\msys2`, `D:\msys64`, `D:\msys2`} {
		p := filepath.Join(base, "usr", "bin", "global.exe")
		if _, err := os.Stat(p); err == nil {
			slog.Debug("gtags-resolve", "found", "msys", "path", p)
			return p, "msys"
		}
	}

	if p, err := exec.LookPath("global"); err == nil {
		slog.Debug("gtags-resolve", "found", "PATH", "path", p)
		return p, "path"
	}
	slog.Debug("gtags-resolve", "global.exe", "not found, falling back to 'global'")
	return "global", ""
}

// gtagsRefSites は GNU Global で word の参照箇所を検索する。
// 各参照行を囲む関数名・定義行を、ファイルごとの関数範囲表から解決して付ける。
// 囲む関数が分からない箇所（プロトタイプ宣言・マクロ定義・型定義の中）も
// 落とさずに返す。何を捨てるかは用途ごとに違うので、決めるのは呼び手の仕事。
//
// GRTAGS（-r）が持つのは「プロジェクト内で定義されている」シンボルへの参照だけ。
// malloc のように定義がツリー外にある関数は GSYMS（-s）側にあり、-r では 0 件になる。
// 索引にありながら 0 件を返すと呼び出し元が無いように見えるので、続けて -s も引く。
//
// maxHits を渡すと、索引が返したヒットをその件数で切ってから解決する（0 = 無制限）。
// 解決はヒットのあるファイルを読んでコメント除去と関数範囲表を作る処理で、
// linux の `ret` のように参照が数十万ある語では、上限の 2000 件しか使わないのに
// 全件を解決して 17 秒かかっていた。切るのを後ろに置くと上限が効かない。
func gtagsRawRefs(ctx context.Context, word, dir string) ([]DefHit, error) {
	hits, err := gtagsRefsWithFlag(ctx, word, dir, "-xr")
	if err != nil || len(hits) > 0 {
		return dropExcludedHits(hits), err
	}
	hits, err = gtagsRefsWithFlag(ctx, word, dir, "-xs")
	return dropExcludedHits(hits), err
}

// ResolveRefSites は索引の生ヒットに、そのファイルを読んで分かることを付ける。
// ファイルごとにコメント除去と関数範囲表を作る処理なので、絞り込みと上限を
// 済ませた後の、実際に返すぶんだけに掛けること。
func ResolveRefSites(hits []DefHit, word string) []CallSite {
	var results []CallSite
	code := codeOnlyCache{}
	for _, h := range hits {
		lines, err := CachedLines(h.File)
		if err != nil {
			continue
		}
		// 絞り込む前に、索引の古さによる行のずれを直す（resolveCallerSites と同じ）
		h.Line = HealLineIn(lines, h.Line, AnchorKey(h.Text))
		// 索引はコメント内の識別子も拾うので、コード部分に無い出現は落とす
		if !code.mentionsInCode(h.File, lines, h.Line, word) {
			continue
		}
		sp, _ := code.containingSpan(h.File, lines, h.Line)
		results = append(results, CallSite{
			Func: sp.Name, File: h.File, Line: sp.Start, Table: sp.Table,
			CallLine: h.Line, Text: callSiteText(lines, h.Line),
		})
	}
	return results
}

// gtagsRefsWithFlag は global の参照系オプション（-xr / -xs）1つぶんを引く。
// 結果は (dir,word,flag) でキャッシュされ、インデックス更新か寿命切れまで保持される。
func gtagsRefsWithFlag(ctx context.Context, word, dir, flag string) ([]DefHit, error) {
	cacheKey := gtagsCacheKey(dir, word) + "|" + flag
	gen := IndexGen(dir)
	if v, ok := _gtagsRefsCache.Load(cacheKey); ok {
		if e := v.(gtagsRefsEntry); e.gen == gen && time.Since(e.storedAt) < _gtagsRefsCacheTTL {
			return e.hits, nil
		}
		_gtagsRefsCache.Delete(cacheKey)
	}
	globalBin := resolveGlobalBin()
	var out []byte
	// 成功実績のある経路が記憶されていれば、失敗確定の直接起動を飛ばす
	if stickyOut, handled, err := runGlobalSticky(ctx, globalBin, dir, word, flag); handled {
		if err != nil {
			return nil, err // 失敗を「無い」として控えない
		}
		maybePreloadDefsAsync(globalBin, dir)
		out = stickyOut
	} else {
		// 問い合わせの ctx で起動する（定義の検索と同じ理由）
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cmd := proc.CommandContext(ctx, globalBin, flag, word)
		cmd.Dir = dir
		cmd.Env = gtagsEnv(dir)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		var err error
		out, err = cmd.Output()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
				slog.Debug("gtags-find-refs no results", "word", word)
				_gtagsRefsCache.Store(cacheKey, gtagsRefsEntry{storedAt: time.Now(), gen: gen})
				return nil, nil
			}
			slog.Warn("gtags-find-refs error", "word", word, "err", err, "stderr", stderr.String())
			return nil, err
		}
		// Cygwin global.exe が native pipe に書けず stdout が空のことがある（GtagsFindDefinitions と同症状）。
		if len(bytes.TrimSpace(out)) == 0 {
			if recovered := recoverEmptyGlobalOutput(ctx, globalBin, dir, word, flag, "gtags-find-refs"); recovered != nil {
				out = recovered
			}
		}
	}
	hits := gtagsParseOutput(out, "ref", dir)
	// 索引が古いと行がずれている。後段は「その行にシンボルが無ければ捨てる」ので、
	// 先に取り直しておかないと、ずれたヒットはコメント扱いで消え、
	// 参照一覧が黙って不完全になる。
	hits = regatherDriftedRefs(hits, word, dir, codeOnlyCache{})
	slog.Debug("gtags-find-refs raw hits", "word", word, "count", len(hits))
	_gtagsRefsCache.Store(cacheKey, gtagsRefsEntry{hits: hits, storedAt: time.Now(), gen: gen})
	return hits, nil
}

// GtagsIndexTime は gtags の索引を最後に書いた時刻（GTAGS・GRTAGS・GPATH のうち新しいもの）。
// `global -u` は変わった分だけを書くので、GTAGS の時刻が変わらないことがある。
func GtagsIndexTime(dir string) (time.Time, bool) {
	var t time.Time
	ok := false
	for _, f := range []string{"GTAGS", "GRTAGS", "GPATH"} {
		if info, err := os.Stat(filepath.Join(dir, f)); err == nil {
			if f == "GTAGS" {
				ok = true
			}
			if info.ModTime().After(t) {
				t = info.ModTime()
			}
		}
	}
	return t, ok
}
