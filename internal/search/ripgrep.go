package search

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/model"
	"github.com/Taka-S-dev/ctrail/internal/proc"
)

// Options は ripgrep の検索オプション。
type Options struct {
	Pattern       string
	Dir           string
	Files         []string // Dir の代わりに特定ファイルのみを対象にする
	CaseSensitive bool
	Regex         bool   // false = literal search
	WordRegexp    bool   // --word-regexp
	FileGlob      string // e.g. "*.c" / "*.h"
	ContextLines  int    // default 3
	MaxResults    int    // 0 = 無制限。全体の件数。超えたら rg を止め、Hits.Truncated を立てる
	MaxPerFile    int    // 0 = 無制限。ファイルごとの件数（rg --max-count）。超えたファイルがあれば Hits.Truncated
	Multiline     bool   // --multiline (-U): パターンを複数行にまたがってマッチ
	Encoding      string // "" = auto (UTF-8), "sjis", "euc-jp" など
	NoIgnore      bool   // --no-ignore: .gitignore / .ignore 等を無視して全ファイルを検索
	MaxThreads    int    // --threads: 0 = rg 既定（全コア）。暗黙のフォールバック検索で PC を占有しないための上限
	// SortPath はファイルをパスの順に読む（rg --sort path）。rg は 1 本のスレッドで読むので
	// 遅くなるが、MaxResults で切った当たりが毎回同じになる
	SortPath bool
}

// ErrStop は SearchStream の callback が「もう要らない」と止めるときに返す。
// 失敗ではないので SearchStream は nil を返す。これ以外の callback のエラーはそのまま返る
// （クライアントへの書き込み失敗などを、正常な終わりと取り違えないため）。
var ErrStop = errors.New("search stopped by the caller")

// Hits は SearchHits の結果。
type Hits struct {
	Matches []model.Match
	// Truncated は上限で読むのをやめたこと。MaxResults を超えるヒットがあったか、
	// MaxPerFile を超えるヒットを持つファイルがあった。Matches は全部ではない
	Truncated bool
}

// Search は ripgrep を呼び出してマッチ一覧を返す。上限で切ったかを知りたいときは
// SearchHits を使う。
func Search(ctx context.Context, opts Options) ([]model.Match, error) {
	h, err := SearchHits(ctx, opts)
	return h.Matches, err
}

// SearchHits は ripgrep を呼び出してマッチ一覧を返す。
// 出力は読みながら組み立て、MaxResults を超える1件目を読んだところで rg を止める。
// 全部を溜めてから切ると、巨大なツリーでは時間もメモリも上限と関係なく使う。
//
// ctx のキャンセル・期限切れは ctx のエラーとして返す（errors.Is で見分けられる）。
// 0件の成功に混ぜると、呼び出し側は探せなかったものを「無い」と言い切ってしまう。
func SearchHits(ctx context.Context, opts Options) (Hits, error) {
	if encs := autoEncodings(opts); encs != nil && opts.SortPath && opts.MaxResults > 0 {
		return sortedHitsByEncoding(ctx, opts, encs)
	}
	return collectHits(ctx, opts, SearchStream)
}

// collectHits は stream の当たりを上限まで集める。
func collectHits(ctx context.Context, opts Options, stream func(context.Context, Options, func(model.Match) error) error) (Hits, error) {
	var h Hits
	perFile := map[string]int{}
	err := stream(ctx, opts, func(m model.Match) error {
		if opts.MaxPerFile > 0 {
			// rg には MaxPerFile+1 件まで頼んである。+1 件目が来たファイルは切れている
			// （ちょうど MaxPerFile 件のファイルを「切った」と言わないため）
			perFile[m.File]++
			if perFile[m.File] > opts.MaxPerFile {
				h.Truncated = true
				return nil
			}
		}
		if opts.MaxResults > 0 && len(h.Matches) >= opts.MaxResults {
			h.Truncated = true
			return ErrStop
		}
		h.Matches = append(h.Matches, m)
		return nil
	})
	if err != nil {
		return Hits{}, err
	}
	return h, nil
}

// sortedHitsByEncoding は、パスの順で上限まで読む検索を符号化ごとに走らせて混ぜる。
// 1 本ずつ続けて読むと、UTF-8 で上限に届いたところで止まり、パスの順で前にある
// Shift-JIS や EUC-JP の当たりを見ないまま「前から N 件」と答えてしまう。
func sortedHitsByEncoding(ctx context.Context, opts Options, encs []string) (Hits, error) {
	var h Hits
	seen := map[string]bool{}
	for _, enc := range encs {
		o := opts
		o.Encoding = enc
		got, err := collectHits(ctx, o, searchStreamOnce)
		if err != nil {
			return Hits{}, err
		}
		h.Truncated = h.Truncated || got.Truncated
		for _, m := range got.Matches {
			k := m.File + "\x00" + strconv.Itoa(m.Line)
			if seen[k] {
				continue
			}
			seen[k] = true
			if enc != "" {
				m.NonUTF8, m.Encoding = true, enc
			}
			h.Matches = append(h.Matches, m)
		}
	}
	SortMatches(h.Matches)
	if len(h.Matches) > opts.MaxResults {
		h.Matches = h.Matches[:opts.MaxResults]
		h.Truncated = true
	}
	return h, nil
}

// rgStderrMax は失敗の説明に付ける rg の stderr の上限。不正な正規表現の説明には足り、
// 読めないファイルが大量にあっても応答が膨らまない。
const rgStderrMax = 4096

// limitedBuffer は先頭 rgStderrMax バイトだけ残す Writer。書き込みは常に成功させる
// （失敗を返すと exec が rg の stderr を読むのをやめ、rg が詰まる）。
type limitedBuffer struct {
	b   []byte
	cut bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	room := rgStderrMax - len(l.b)
	switch {
	case room >= len(p):
		l.b = append(l.b, p...)
	case room > 0:
		l.b = append(l.b, p[:room]...)
		l.cut = true
	case len(p) > 0:
		l.cut = true
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	if l.cut {
		return string(l.b) + "..."
	}
	return string(l.b)
}

// ErrNoRipgrep は rg を起動できない（入っていない、PATH に無い）こと。答えの一部だけを
// 「全部」として返さないよう、rg が要る問いはこのエラーで終わる。
var ErrNoRipgrep = errors.New("ripgrep (rg) is not installed or not on PATH; this question needs it (install it: scoop install ripgrep, apt install ripgrep, brew install ripgrep)")

// rgStartError は rg を起動できなかった誤りを直す。見つからないなら ErrNoRipgrep。
func rgStartError(err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return ErrNoRipgrep
	}
	return fmt.Errorf("rg start failed: %w", err)
}

// rgExitError は rg の終了を結果に直す。終了コード 1 は「一致なし」で正常。
// それ以外（2 = 不正なパターン・読めないパスなど）は stderr を添えた失敗。
func rgExitError(err error, stderr *limitedBuffer) error {
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return ErrNoRipgrep
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return fmt.Errorf("rg failed: %w: %s", err, msg)
	}
	return fmt.Errorf("rg failed: %w", err)
}

func buildArgs(opts Options) []string {
	args := []string{"--json"}

	if !opts.CaseSensitive {
		args = append(args, "--ignore-case")
	}
	if !opts.Regex {
		args = append(args, "--fixed-strings")
	}
	if opts.WordRegexp {
		args = append(args, "--word-regexp")
	}
	if opts.Multiline {
		args = append(args, "--multiline")
	}
	if opts.Encoding != "" {
		args = append(args, "--encoding", opts.Encoding)
	}
	if opts.NoIgnore {
		// .gitignore / .ignore / .rgignore を無視して全ファイルを検索する。
		args = append(args, "--no-ignore")
	}
	if opts.MaxThreads > 0 {
		args = append(args, "--threads", strconv.Itoa(opts.MaxThreads))
	}
	if opts.SortPath {
		args = append(args, "--sort", "path")
	}
	// ctags / gtags の索引ファイルは既定で検索から除外する。tags は巨大な
	// プレーンテキストで、シンボル名でも定義パターン断片でも大量にマッチして
	// ノイズになる (スキャン自体も遅い)。
	// anchored glob (`!/tags`) は、rg が glob を検索ルートではなくカレント
	// ディレクトリ基準で照合するため、cwd の外のルートを検索すると効かない
	// （実測: 同じ glob がツリー内から実行すると効き、外からだと効かない）。
	// そのため unanchored で除外するが、検索 root 直下に「ファイルとして」存在するときに
	// 限定して、索引を置いていないプロジェクトの tags/ ディレクトリ等を
	// 巻き添えにしない。ユーザー glob はこの後ろに付く = rg は後勝ちなので、
	// 明示的に glob で tags を指定すれば索引ファイル自体の検索もできる。
	if opts.Dir != "" {
		for _, name := range []string{"tags", "TAGS", "GTAGS", "GRTAGS", "GPATH"} {
			if fi, err := os.Stat(filepath.Join(opts.Dir, name)); err == nil && !fi.IsDir() {
				args = append(args, "--glob", "!"+name)
			}
		}
	}
	// 含めるファイルは大文字小文字を区別しない。Windows と macOS のファイル
	// システムが区別しないので、`*.c` で `FOO.C` が外れると見落としに気づけない
	for _, g := range splitGlobs(opts.FileGlob) {
		args = append(args, "--iglob", g)
	}
	// プロジェクト設定の除外。--glob より後ろに置く。rg は後勝ちなので、
	// 検索ごとの絞り込みで「対象外」の宣言を覆せないようにする
	args = append(args, RgIgnoreArgs(opts.excludeScope())...)
	args = append(args, "--context", strconv.Itoa(opts.ContextLines))
	if opts.MaxPerFile > 0 {
		// 1件多く頼み、そのファイルが上限で切れたかを SearchHits が見分けられるようにする
		args = append(args, "--max-count", strconv.Itoa(opts.MaxPerFile+1))
	}
	args = append(args, "--", opts.Pattern)
	if len(opts.Files) > 0 {
		args = append(args, opts.Files...)
	} else {
		args = append(args, opts.Dir)
	}
	return args
}

// SortMatches は当たりをパス、行、桁の順に並べる。rg は複数のスレッドで読むので、
// 当たりの順は呼ぶたびに変わる。パスは区切りごとに比べる（rg --sort path と同じ順）。
func SortMatches(ms []model.Match) {
	sort.SliceStable(ms, func(i, j int) bool {
		a, b := ms[i], ms[j]
		if a.File != b.File {
			return PathLess(a.File, b.File)
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
}

// PathLess はパスを区切り（/ と \）ごとに比べる。"a/b.c" は "a.c" より前（ディレクトリの
// 中身は、そのディレクトリの名前の位置に並ぶ）。
func PathLess(a, b string) bool {
	sep := func(r rune) bool { return r == '/' || r == '\\' }
	pa, pb := strings.FieldsFunc(a, sep), strings.FieldsFunc(b, sep)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return len(pa) < len(pb)
}

// splitGlobs はスペース / カンマ区切りの glob 指定を個別の glob に分割する。
func splitGlobs(glob string) []string {
	return strings.FieldsFunc(glob, func(r rune) bool {
		return r == ' ' || r == ','
	})
}

// GlobMatchesAnyFile は dir 配下に glob へマッチするファイルが1つでも存在するか返す。
// 0件検索の「glob が1ファイルにもマッチしていない」ヒント用。
// 判定できない場合（rg 不在・タイムアウト等）は true を返し、ヒントを出さない側に倒す。
func GlobMatchesAnyFile(ctx context.Context, dir, glob string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	args := []string{"--files"}
	for _, g := range splitGlobs(glob) {
		args = append(args, "--iglob", g)
	}
	args = append(args, dir)
	cmd := proc.CommandContext(ctx, "rg", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return true
	}
	if err := cmd.Start(); err != nil {
		return true
	}
	// 1行読めた時点で「マッチあり」が確定するので rg を止める
	line, readErr := bufio.NewReader(stdout).ReadString('\n')
	cancel()
	_ = cmd.Wait()
	if line != "" {
		return true
	}
	// 直後の cancel() で ctx.Err() は常に非 nil になるため、
	// 「読み切る前にタイムアウトした = 未判定」は DeadlineExceeded だけで見る
	if readErr != nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return true
	}
	return false
}

// ripgrep --json の各行は以下のいずれか:
//   {"type":"begin",   "data":{"path":...}}
//   {"type":"context", "data":{"path":...,"line_number":N,"lines":{"text":"..."}}}
//   {"type":"match",   "data":{"path":...,"line_number":N,"lines":{"text":"..."},"submatches":[...]}}
//   {"type":"end",     "data":{...}}
//   {"type":"summary", "data":{...}}

type rgEvent struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type rgMatchData struct {
	Path       rgText       `json:"path"`
	LineNumber int          `json:"line_number"`
	Lines      rgText       `json:"lines"`
	Submatches []rgSubmatch `json:"submatches"`
}

type rgContextData struct {
	Path       rgText `json:"path"`
	LineNumber int    `json:"line_number"`
	Lines      rgText `json:"lines"`
}

// rgText は ripgrep の JSON 出力の文字列フィールド。
// UTF-8 として有効なら text、無効なら bytes（base64）が入る。
type rgText struct {
	Text  string `json:"text"`
	Bytes string `json:"bytes"`
}

// Decode は text を優先し、無ければ bytes を base64 デコードして
// SJIS/EUC-JP フォールバック付きで UTF-8 に変換する。
// 2 つ目の戻り値は bytes フィールド経由（非 UTF-8）だったかを示す。
func (t rgText) Decode() (string, bool) {
	if t.Bytes != "" {
		if b, err := base64.StdEncoding.DecodeString(t.Bytes); err == nil {
			return string(toUTF8(b)), true
		}
	}
	return t.Text, false
}

type rgSubmatch struct {
	Match rgText `json:"match"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

func parseOutput(data []byte, query string, ctxLines int) ([]model.Match, error) {
	var results []model.Match
	err := parseStream(bytes.NewReader(data), query, ctxLines, func(m model.Match) bool {
		results = append(results, m)
		return true
	})
	return results, err
}

// parseStream は rg --json の出力を読みながら Match を組み立てて emit に渡す。
// emit が false を返したら読むのをやめる（残りの出力は呼び出し側が始末する）。
func parseStream(r io.Reader, query string, ctxLines int, emit func(model.Match) bool) error {
	stopped := false

	// ファイルごとに context + match イベントをバッファして Match を組み立てる
	var snippetBuf []model.SnippetLine
	// recent は直前のヒットより後ろの context 行。次のヒットの前の行の候補
	var recent []model.SnippetLine
	var currentMatch *model.Match

	flush := func() {
		if currentMatch != nil && !stopped {
			currentMatch.Snippet = snippetBuf
			currentMatch.Kind = ClassifyKind(currentMatch.Text, snippetBuf, currentMatch.Line)
			stopped = !emit(*currentMatch)
			currentMatch = nil
			snippetBuf = nil
		}
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

	for !stopped && scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev rgEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}

		switch ev.Type {
		case "begin":
			flush()
			recent = nil

		case "context":
			var d rgContextData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				continue
			}
			text, _ := d.Lines.Decode()
			sl := model.SnippetLine{
				Line:    d.LineNumber,
				Text:    strings.TrimRight(text, "\n"),
				IsMatch: false,
			}
			// 直前のヒットの後ろの範囲を過ぎた行は、次のヒットの前の行。
			// 前のヒットに付けると、次のヒットは前の行を失う
			if currentMatch != nil && ctxLines > 0 && d.LineNumber > currentMatch.Line+ctxLines {
				flush()
			}
			if currentMatch != nil {
				snippetBuf = append(snippetBuf, sl)
			}
			recent = append(recent, sl)

		case "match":
			var d rgMatchData
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				continue
			}
			// 直前の pending match を先に flush
			flush()
			// 前の行は、前のヒットの後ろの行と重なっていても次のヒットにも付ける
			snippetBuf = nil
			for _, sl := range recent {
				if ctxLines <= 0 || sl.Line >= d.LineNumber-ctxLines {
					snippetBuf = append(snippetBuf, sl)
				}
			}
			recent = nil
			col := 1
			if len(d.Submatches) > 0 {
				col = d.Submatches[0].Start + 1
			}
			path, pathFB := d.Path.Decode()
			lineText, lineFB := d.Lines.Decode()
			id := matchID(path, d.LineNumber, col)
			m := model.Match{
				ID:      id,
				File:    path,
				Line:    d.LineNumber,
				Col:     col,
				Text:    strings.TrimRight(lineText, "\n"),
				Query:   query,
				NonUTF8: pathFB || lineFB,
			}
			// 直前の context 行をスニペットに含める
			snip := make([]model.SnippetLine, len(snippetBuf))
			copy(snip, snippetBuf)
			snip = append(snip, model.SnippetLine{
				Line:    d.LineNumber,
				Text:    strings.TrimRight(lineText, "\n"),
				IsMatch: true,
			})
			currentMatch = &m
			snippetBuf = snip

		case "end":
			flush()
		}
	}
	flush()
	if stopped {
		return nil
	}
	return scanner.Err()
}

func matchID(file string, line, col int) string {
	h := sha1.New()
	fmt.Fprintf(h, "%s:%d:%d", file, line, col)
	return fmt.Sprintf("%x", h.Sum(nil))[:16]
}

// SearchStream は ripgrep の出力を読みながら1件ずつ callback に渡す。
// callback が ErrStop を返すとそこで rg を止めて nil を返す。ほかのエラーを返すと
// 止めてそのエラーを返す。
//
// 戻り値は次のように分ける。呼び出し側が「無い」「探せなかった」「切った」を
// 取り違えないため:
//   - 一致なし（rg の終了コード 1）は nil
//   - ctx のキャンセル・期限切れは ctx のエラー（errors.Is で見分けられる）
//   - rg の失敗（不正なパターンなど）は stderr を添えたエラー
//   - 出力の読み取りの失敗はそのエラー
//
// 読む goroutine が rg の stdout を読んで matchCh に積み、呼び出し元の goroutine が
// callback を呼ぶ。分けておくと、書き込みが詰まっても rg のパイプが満杯にならない。
func SearchStream(ctx context.Context, opts Options, callback func(model.Match) error) error {
	encs := autoEncodings(opts)
	if encs == nil {
		return searchStreamOnce(ctx, opts, callback)
	}
	// 日本語などの ASCII でない文字を探すときは、UTF-8 のほかに Shift-JIS と EUC-JP でも
	// 読む。rg はパターンを UTF-8 のバイトで比べるので、Shift-JIS のファイルの同じ文字には
	// 当たらない（古い C のコードには多い）。同じ行は 1 回だけ渡す
	seen := map[string]bool{}
	for _, enc := range encs {
		o := opts
		o.Encoding = enc
		stopped := false
		err := searchStreamOnce(ctx, o, func(m model.Match) error {
			k := m.File + "\x00" + strconv.Itoa(m.Line)
			if seen[k] {
				return nil
			}
			seen[k] = true
			if enc != "" {
				m.NonUTF8, m.Encoding = true, enc
			}
			err := callback(m)
			stopped = errors.Is(err, ErrStop)
			return err
		})
		if err != nil || stopped {
			return err
		}
	}
	return nil
}

// autoEncodings は、符号化を指定されずに ASCII でない文字を探すとき、順に読む符号化
// （"" は rg の既定の UTF-8）。それ以外は nil。
func autoEncodings(opts Options) []string {
	if opts.Encoding != "" {
		return nil
	}
	for i := 0; i < len(opts.Pattern); i++ {
		if opts.Pattern[i] >= 0x80 {
			return []string{"", "sjis", "euc-jp"}
		}
	}
	return nil
}

// searchStreamOnce は SearchStream の 1 回の rg（1 つの符号化）。
func searchStreamOnce(ctx context.Context, opts Options, callback func(model.Match) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.ContextLines == 0 {
		opts.ContextLines = 6
	} else if opts.ContextLines < 0 {
		opts.ContextLines = 0 // -1 = コンテキスト行なし
	}

	innerCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := proc.CommandContext(innerCtx, "rg", buildArgs(opts)...)
	cmd.Dir = RgWorkDir(opts.excludeScope()) // 除外パターンの基準。空なら exec 側の既定のまま
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return rgStartError(err)
	}

	const chanBuf = 512
	matchCh := make(chan model.Match, chanBuf)
	scanErr := make(chan error, 1)

	go func() {
		defer close(matchCh)
		err := parseStream(stdout, opts.Pattern, opts.ContextLines, func(m model.Match) bool {
			select {
			case matchCh <- m:
				return true
			case <-innerCtx.Done():
				return false
			}
		})
		// 止めた後も rg がパイプへの書き込みで詰まらないよう残りを読み捨てる。
		// こうしておけば cmd.Wait() はすぐに返る
		_, _ = io.Copy(io.Discard, stdout)
		scanErr <- err
	}()

	var cbErr error
	for m := range matchCh {
		if cbErr != nil {
			continue // goroutine が matchCh を閉じるまで読み捨て
		}
		// 上限を数える前に落とす。後ろで落とすと除外したぶんが件数を食う
		if IsExcluded(m.File) {
			continue
		}
		if err := callback(m); err != nil {
			cbErr = err
			cancel() // rg と読む goroutine に中断を知らせる
		}
	}
	readErr := <-scanErr
	waitErr := cmd.Wait() // 読み終えてから待つ（Wait はパイプを閉じる）

	switch {
	case errors.Is(cbErr, ErrStop):
		// 止めるために rg を kill したので、その終了は失敗ではない
		return nil
	case cbErr != nil:
		return cbErr
	case ctx.Err() != nil:
		return ctx.Err()
	case readErr != nil:
		return fmt.Errorf("reading rg output: %w", readErr)
	}
	return rgExitError(waitErr, &stderr)
}
