package search

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/model"
	"github.com/Taka-S-dev/ctrail/internal/proc"
)

// DefHit は定義箇所の1件。
type DefHit struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
	// Name はシンボル名。検索語がそのまま名前になる経路（gtags / rg）では空で、
	// 索引から名前を読み出すシンボル名検索でだけ埋まる。Text を名前と定義行の
	// どちらの意味でも使っていたのを分離したもの。
	Name   string `json:"name,omitempty"`
	Kind   string `json:"kind"`             // "define" / "struct" / "enum" / "union" / "typedef" / "func"
	Engine string `json:"engine,omitempty"` // 解決に使ったバックエンド ("gtags" / "ctags" / "rg")。API レイヤで後付けされる
	// Owner はメンバ（kind "member"）の所属する struct / union 名。ctags の
	// struct: フィールドから。同名のメンバが別の型に何十もある（linux の read）
	// ので、受け手の型が分かる場面ではこれで絞る
	Owner string `json:"owner,omitempty"`
	// Scope は C++ の名前の囲み（ctags の class: / namespace: / struct: / union: フィールドの
	// 値そのもの。`ns::inner`）。`ns::foo` のような修飾名を絞るのに使う。ctags だけが埋める
	Scope string `json:"scope,omitempty"`
	// Healed は索引の行番号が現在のファイルとずれていて、着地点を動かしたこと。
	// 黙って動かすと、外したときに気づく手掛かりが無くなるので利用者に見せる。
	// API レイヤで後付けされる。
	Healed bool `json:"healed,omitempty"`
}

// _defRgThreads は定義検索フォールバックの rg スレッド上限。
// 定義を引く裏で暗黙に走る検索（利用者が明示した検索ではない）が
// PC 全体を占有しないための行儀。明示的なテキスト検索には適用しない。
// 固定値だとコア数の多いマシンで不必要に遅くなるため、半分を 2〜8 に丸める。
var _defRgThreads = min(8, max(2, runtime.NumCPU()/2))

// FindDefinitions は word の定義候補を ripgrep で検索して返す。
// glob が空なら全ファイルが対象。
func FindDefinitions(ctx context.Context, word, dir, glob string) ([]DefHit, error) {
	return FindDefinitionsN(ctx, word, dir, glob, 50)
}

// FindDefinitionsSmart はヒューリスティック探索で定義を高速に見つける。
//
// 全探索を同時起動し、近い順に優先して最初のヒットを返す。
//
//	level 0: インクルードチェーン + 対応 .c ファイル（意味的な近さ・最優先）
//	level 1: currentFile と同じディレクトリ
//	level 2: 親ディレクトリ
//	...
//	level N: root 全体（フォールバック）
//
// 結果は控えない（控えるかは呼び出し元が決める）。
func FindDefinitionsSmart(ctx context.Context, word, currentFile, root, glob string) ([]DefHit, error) {
	if word == "" || root == "" {
		return nil, nil
	}
	t0 := time.Now()

	// walk ディレクトリを近い順にリストアップ
	var walkDirs []string
	if currentFile != "" {
		dir := filepath.Dir(currentFile)
		for {
			rel, err := filepath.Rel(root, dir)
			if err != nil || strings.HasPrefix(rel, "..") {
				break
			}
			walkDirs = append(walkDirs, dir)
			if dir == root {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	if len(walkDirs) == 0 {
		walkDirs = []string{root}
	}

	// level 0: Phase0、level 1〜N: walkDirs
	total := 1 + len(walkDirs)

	innerCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan levelResult, total)

	// level 0: インクルードチェーン + 対応 .c ファイル
	go func() {
		var hits []DefHit
		var err error
		if currentFile != "" {
			incs, _ := GetFileIncludes(currentFile, root)
			seenFiles := map[string]bool{}
			var files []string
			addFile := func(f string) {
				// パス正規化して重複排除
				f = filepath.Clean(f)
				if !seenFiles[f] {
					seenFiles[f] = true
					files = append(files, f)
				}
			}
			addFile(currentFile)
			var hFiles []string
			for _, inc := range incs {
				if inc.ID != "" {
					abs := filepath.Join(root, inc.ID)
					addFile(abs)
					hFiles = append(hFiles, abs)
				}
			}
			cFiles, cerr := findSiblingCFiles(innerCtx, root, hFiles)
			for _, f := range cFiles {
				addFile(f)
			}
			slog.Debug("FindDefinitionsSmart phase0 files", "headers", len(hFiles), "c_siblings", len(cFiles))
			if len(files) > 0 {
				hits, err = findDefinitionsInFiles(innerCtx, word, files)
			}
			if err == nil && len(hits) == 0 {
				err = cerr // 対応する .c を探せなかったなら、ここで見つからないことは確かでない
			}
		}
		ch <- levelResult{0, hits, err}
	}()

	// level 1〜N: 階層的 walk
	for i, d := range walkDirs {
		go func(level int, dir string) {
			var hits []DefHit
			var err error
			if dir == root {
				hits, err = FindDefinitionsN(innerCtx, word, root, glob, 1)
			} else {
				files := listFilesInDir(dir, glob)
				if len(files) > 0 {
					hits, err = findDefinitionsInFiles(innerCtx, word, files)
				}
			}
			ch <- levelResult{level, hits, err}
		}(i+1, d)
	}

	return collectNearest(ctx, cancel, ch, total, t0)
}

// levelResult は1つの探索レベルの結果。
type levelResult struct {
	level int
	hits  []DefHit
	err   error
}

// collectNearest は各レベルの結果を届いた順に受け取り、近い順に採用できる
// ものが揃った時点で返す。近いレベルが未完のあいだは、遠いレベルが先に
// ヒットしても採用しない（近さが優先順位そのものなので）。
//
// 見つからないときだけ全レベルの完了待ちになる。ここで打ち切りを見ていないと、
// どれか1つのレベルが返らないだけで検索全体が永久に止まり、呼び出し元が
// 付けた打ち切りの天井も効かなくなる（答えが返らないまま止まる）。
func collectNearest(ctx context.Context, cancel context.CancelFunc, ch <-chan levelResult, total int, t0 time.Time) ([]DefHit, error) {
	received := make([]levelResult, total)
	done := make([]bool, total)
	for count := 0; count < total; count++ {
		var r levelResult
		select {
		case r = <-ch:
		case <-ctx.Done():
			return nil, ctx.Err() // 打ち切りは「定義なし」の確定ではない
		}
		received[r.level] = r
		done[r.level] = true

		for i := 0; i < total; i++ {
			if !done[i] {
				break // 近いレベルがまだ未完
			}
			if len(received[i].hits) == 0 {
				continue
			}
			// root レベル（最後）は宣言フォールバックも許容する
			isRoot := i == total-1
			hasDef := false
			for _, h := range received[i].hits {
				if isDefinitionHit(h) {
					hasDef = true
					break
				}
			}
			if hasDef || isRoot {
				cancel()
				slog.Debug("FindDefinitionsSmart hit", "level", i, "hits", len(received[i].hits), "has_def", hasDef, "elapsed", time.Since(t0))
				return received[i].hits, received[i].err
			}
			// 宣言のみ → 次のレベルを試す
		}
	}
	// どのレベルでも見つからなかった。探せなかったレベルがあれば、その失敗を返す
	// （rg の失敗を「定義なし」と読ませない）
	for _, r := range received {
		if r.err != nil {
			return nil, r.err
		}
	}
	return nil, nil
}

// listFilesInDir はディレクトリ直下のファイル（サブディレクトリは含まない）を返す。
// glob が指定されている場合はファイル名でフィルタする（例: "*.c,*.h"）。
func listFilesInDir(dir, glob string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	globs := strings.FieldsFunc(glob, func(r rune) bool { return r == ',' || r == ' ' })
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if len(globs) == 0 {
			files = append(files, filepath.Join(dir, name))
			continue
		}
		for _, g := range globs {
			if matched, _ := filepath.Match(g, name); matched {
				files = append(files, filepath.Join(dir, name))
				break
			}
		}
	}
	return files
}

// findSiblingCFiles は .h/.hpp ファイルのリストから同名の .c ファイルを root 以下で探す。
// 例: include/linux/bpf.h → kernel/bpf/bpf.c
// rg --files -g bpf.c -g filter.c root を1回呼ぶだけなので高速。
// rg の失敗は返す（終了コード 1 は対応する .c が無いだけ）。
func findSiblingCFiles(ctx context.Context, root string, hFiles []string) ([]string, error) {
	seen := map[string]bool{}
	var args []string
	args = append(args, "--files")
	for _, f := range hFiles {
		base := filepath.Base(f)
		ext := strings.ToLower(filepath.Ext(base))
		if ext == ".h" || ext == ".hpp" {
			cName := strings.TrimSuffix(base, filepath.Ext(base)) + ".c"
			if !seen[cName] {
				seen[cName] = true
				args = append(args, "-g", cName)
			}
		}
	}
	if len(seen) == 0 {
		return nil, nil
	}
	args = append(args, root)
	cmd := proc.CommandContext(ctx, "rg", args...)
	var stdout bytes.Buffer
	var stderr limitedBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := rgExitError(err, &stderr); err != nil {
			return nil, err
		}
	}
	var result []string
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if line = strings.TrimRight(line, "\r"); line != "" {
			result = append(result, line)
		}
	}
	return result, nil
}

// definitionPattern は word（正規表現エスケープ済み）の定義行を 1 回の rg で
// 全種類まとめて拾うパターン。
func definitionPattern(esc string) string {
	return `(?:` +
		`#\s*define\s+` + esc + `\b` +
		`|^\s*(?:typedef\s+)?(?:struct|union)\s+` + esc + `\s*(?:\{|$)` +
		`|^\s*(?:typedef\s+)?enum\s+` + esc + `\s*(?:\{|$)` +
		`|\btypedef\b.+\b` + esc + `\b\s*;` +
		`|^\s*\}\s*` + esc + `\s*;` +
		`|^\s+` + esc + `\b\s*[,=]` +
		`|^[^\s#/*].*\b` + esc + `\s*\(` +
		// 戻り値型を前の行に置く書き方（GNU 流）。名前が列 0 から始まるので
		// 上の「型 名前(」の形には当たらない。列 0 の `名前(` はファイルスコープの
		// マクロ呼び出し（`DECLARE_X(...)` の列）でもあるので、拾った後に
		// gnuDefinitionLine で前の行を見て選り分ける
		`|^` + esc + `\s*\(` +
		// 戻り値のポインタの * を名前の行に置く書き方（`STACK_OF(X)` の次の行の `*f(`）。
		// コメントの続きの行は ` * ` と空白から始まるので当たらない
		`|^\*+` + esc + `\s*\(` +
		`)`
}

// gnuDefinitionLine は、列 0 の `名前(` 行が関数定義の名前行かを前の行で判定する。
//
//	static int                      ← 型だけの行（末尾は識別子か *）
//	padlock_ciphers(ENGINE *e, ...) ← この行
//
// 前の行が `;` `}` `\` で終わる・`#` で始まる・それ自体が列 0 の `識別子(...)`
// （マクロ呼び出しの列）なら、この行は定義の名前行ではない。前の行が無ければ
// 判定できないので定義として残す。
func gnuDefinitionLine(file string, line int) bool {
	lines, err := CachedLines(file)
	if err != nil || line < 2 || line > len(lines) {
		return true
	}
	for i := line - 2; i >= 0 && i >= line-4; i-- {
		prev := stripLineComment(strings.TrimSpace(lines[i]))
		if prev == "" {
			return false // 空行の直後に名前だけの行が来る定義は無い（型の行が要る）
		}
		if strings.HasSuffix(prev, "*/") {
			continue // 直前のコメント行は飛ばして型の行を見る
		}
		if strings.HasPrefix(prev, "#") || strings.HasSuffix(prev, ";") ||
			strings.HasSuffix(prev, "}") || strings.HasSuffix(prev, "\\") {
			return false
		}
		return !reSignatureStart.MatchString(prev)
	}
	return true
}

// findDefinitionsInFiles は特定ファイルリストだけを対象に定義検索する。
func findDefinitionsInFiles(ctx context.Context, word string, files []string) ([]DefHit, error) {
	esc := regexp.QuoteMeta(word)
	combined := definitionPattern(esc)
	matches, err := Search(ctx, Options{
		Pattern:       combined,
		Files:         files,
		Regex:         true,
		CaseSensitive: true,
		ContextLines:  -1,
		MaxPerFile:    20,
		MaxThreads:    _defRgThreads,
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var results []DefHit
	for _, m := range matches {
		key := fmt.Sprintf("%s:%d", m.File, m.Line)
		if seen[key] {
			continue
		}
		seen[key] = true
		if namedAtColumn0(m.Text, word) && !gnuDefinitionLine(m.File, m.Line) {
			continue
		}
		results = append(results, DefHit{
			File: m.File,
			Line: m.Line,
			Text: strings.TrimSpace(m.Text),
			Kind: classifyLineKind(m.Text),
		})
	}
	return preferDefinitionHitsFor(results, word), nil
}

// FindDefinitionsN は最大件数を指定できる FindDefinitions。
//
// 実行戦略:
//   - 全パターン（define / struct / enum / typedef / func）を1つの正規表現に統合して
//     rg を1回だけ呼ぶ（パターンごとに起動すると 7 プロセスになる）。
//   - 各ヒットの kind はマッチ行のテキストから事後判定する。
func FindDefinitionsN(ctx context.Context, word, dir, glob string, maxPerQuery int) ([]DefHit, error) {
	if word == "" || dir == "" {
		return nil, nil
	}

	esc := regexp.QuoteMeta(word)

	// 全定義パターンを OR で結合（1回の rg 呼び出しで全種類を検索）
	combined := definitionPattern(esc)

	t1 := time.Now()
	opts := Options{
		Pattern:       combined,
		Dir:           dir,
		FileGlob:      glob,
		Regex:         true,
		CaseSensitive: true,
		ContextLines:  -1,
		MaxThreads:    _defRgThreads,
	}

	// SearchStream を使い、実態（定義）を maxPerQuery 件見つけた時点で rg を即 kill する。
	// 宣言（行末 ; など）はカウントせず収集のみ行う。
	// これにより「.h の宣言を先に見つけても続行し、.c の定義で即終了」が実現できる。
	seen := map[string]bool{}
	var results []DefHit
	defCount := 0
	if err := SearchStream(ctx, opts, func(m model.Match) error {
		key := fmt.Sprintf("%s:%d", m.File, m.Line)
		if seen[key] {
			return nil
		}
		seen[key] = true
		if namedAtColumn0(m.Text, word) && !gnuDefinitionLine(m.File, m.Line) {
			return nil
		}
		hit := DefHit{
			File: m.File,
			Line: m.Line,
			Text: strings.TrimSpace(m.Text),
			Kind: classifyLineKind(m.Text),
		}
		results = append(results, hit)
		// 字下げされた `名前,` は enum のメンバーと分類されるが、関数ポインタの
		// 表（ops 構造体の初期化子）に並ぶ関数名も同じ形をしている。これを
		// 実態と数えると、表の行が 5 つ並んだ時点で rg を止めてしまい、その後に
		// ある本物の関数定義に届かない（実測: curl の rtmp_disconnect）
		if isDefinitionHit(hit) && hit.Kind != "enum_member" {
			defCount++
			if defCount >= maxPerQuery {
				return ErrStop // 実態を maxPerQuery 件確認した時点で rg を kill
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// K&R スタイル: 関数名と ( が別行のケース（例: "void func\n(\n..."）
	// 通常検索でヒットしなかった場合のみ multiline で補完
	if len(results) == 0 && ctx.Err() == nil {
		karPattern := `^[^\s#/*].*\b` + esc + `\s*\n\s*\(`
		karMatches, karErr := Search(ctx, Options{
			Pattern:       karPattern,
			Dir:           dir,
			FileGlob:      glob,
			Regex:         true,
			CaseSensitive: true,
			ContextLines:  -1,
			MaxPerFile:    maxPerQuery,
			Multiline:     true,
			MaxThreads:    _defRgThreads,
		})
		if karErr == nil {
			for _, m := range karMatches {
				key := fmt.Sprintf("%s:%d", m.File, m.Line)
				if seen[key] {
					continue
				}
				seen[key] = true
				results = append(results, DefHit{
					File: m.File,
					Line: m.Line,
					Text: strings.TrimSpace(m.Text),
					Kind: "func",
				})
			}
		}
	}

	results = preferDefinitionHitsFor(results, word)

	slog.Debug("FindDefinitions", "word", word, "hits", len(results), "elapsed", time.Since(t1))
	return results, nil
}

// 定義 vs 宣言 フィルタ（gtags / ripgrep 共通）
// preferDefinitionHits は宣言より定義（実態）を優先して返す。
//
// 優先順位:
//  1. テキスト判定: 行末が`;` → 宣言を除外。`{`あり or 次行が`{` → 定義として残す。
//  2. 拡張子ヒント: 定義の中で .c/.cpp 等があれば .h/.hpp を除外。
//
// func 以外の kind（#define, struct 等）は常に定義として扱う。
// reSignatureStart は列0から始まる「識別子(」= 関数名と引数リストの開始行。
var reSignatureStart = regexp.MustCompile(`^[A-Za-z_]\w*\s*\(`)

// isAnnotationLine は、その行が「次行に本名がある関数の注釈行」かを返す。
//
//	void __acquires(&lock->lock)          ← この行
//	__libeth_xdpsq_lock(struct ...)       ← 本当の関数名
//	{
//
// カーネルの sparse 注釈（__acquires / __releases 等）はこの形で書かれるため、
// 注釈名を検索すると「関数定義」に見えてしまい、無関係な関数の本体を
// その注釈の実装として返してしまう。
func isAnnotationLine(file string, line int) bool {
	lines, err := CachedLines(file)
	if err != nil || line < 1 || line > len(lines) {
		return false
	}
	cur := strings.TrimSpace(lines[line-1])
	if strings.Contains(cur, "{") || strings.HasSuffix(cur, ";") {
		return false // 本体が始まっている / 宣言なら注釈行ではない
	}
	for i := line; i < len(lines) && i < line+3; i++ {
		next := strings.TrimSpace(lines[i])
		if next == "" {
			continue
		}
		// 次の行が属性マクロ（Linux の `__must_hold(__rq_lockp(rq))`）で、この行の名前が属性で
		// なければ（`pick_next_task(struct rq *rq, ...)`）、この行が関数の名前の行で、次の行は
		// その後ろの注釈。逆の形（この行が `void __acquires(&l)`、次の行が `__libeth_x(...)`）
		// と見分けるのは、この行の括弧の前の名前が属性かどうか
		if strings.HasPrefix(next, "__") {
			if m := reCallNameFirst.FindStringSubmatch(cur); m != nil && !strings.HasPrefix(m[1], "__") {
				return false
			}
		}
		return reSignatureStart.MatchString(next)
	}
	return false
}

// reFuncNameCandidate は "識別子(" の出現を順に拾う。
var reFuncNameCandidate = regexp.MustCompile(`([A-Za-z_]\w*)\s*\(`)

// funcNameOnLine は関数定義行から関数名を返す。
// 行内で最初に現れる "識別子(" が関数名で、それ以降の
// __acquires(...) / __must_hold(...) 等は後置の注釈。
func funcNameOnLine(text string) string {
	for _, m := range reFuncNameCandidate.FindAllStringSubmatch(text, -1) {
		if !ctKeywords[m[1]] {
			// `STACK_OF(X509) *f(` の関数名は f（戻り値の型を作るマクロの後ろ）
			if real, ok := MacroMisread(m[1], text, nil); ok {
				return real
			}
			return m[1]
		}
	}
	return ""
}

// preferDefinitionHits は宣言より定義を優先する。word を渡すと、
// 関数定義行のうち「その名前が関数名ではない」ヒットを落とす
// （sparse 注釈のように、他の関数のシグネチャに現れるだけの名前）。
func preferDefinitionHitsFor(hits []DefHit, word string) []DefHit {
	if word == "" {
		return preferDefinitionHits(hits)
	}
	filtered := make([]DefHit, 0, len(hits))
	for _, h := range hits {
		if h.Kind == "func" {
			next := func() string {
				if ls, err := CachedLines(h.File); err == nil && h.Line >= 1 && h.Line < len(ls) {
					return ls[h.Line]
				}
				return ""
			}
			if _, ok := MacroMisread(word, h.Text, next); ok {
				continue // `STACK_OF(X)` の行の次に `*f(` が続く。word を型に使った f の定義
			}
			if name := funcNameOnLine(h.Text); name != "" && name != word && isDefinitionHit(h) {
				slog.Debug("preferDefinitionHits skip: word is not the function name",
					"word", word, "func", name, "file", h.File, "line", h.Line)
				continue
			}
		}
		filtered = append(filtered, h)
	}
	return preferDefinitionHits(filtered)
}

func preferDefinitionHits(hits []DefHit) []DefHit {
	var defs []DefHit
	for _, h := range hits {
		isDef := isDefinitionHit(h)
		if isDef && h.Kind == "func" && isAnnotationLine(h.File, h.Line) {
			slog.Debug("preferDefinitionHits skip annotation line", "file", h.File, "line", h.Line, "text", h.Text)
			continue
		}
		slog.Debug("preferDefinitionHits", "file", h.File, "line", h.Line, "text", h.Text, "isDef", isDef)
		if isDef {
			defs = append(defs, h)
		}
	}
	candidates := hits
	if len(defs) > 0 {
		candidates = defs
	}
	// 定義の中に実装ファイル（.c/.cpp 等）があればヘッダを除外
	return demoteNonSource(filterImplFiles(candidates))
}

// demoteNonSource は C/C++ のソースでないファイルの定義を後ろへ回す。
//
// doxygen 出力を索引に含んだツリーでは、生成 HTML が定義として先頭に来る
// （実測: openssl で handshake_func が 359.html:4 に解決され、本物の
// ssl_local.h:1092 が2番目になっていた）。HTML に C の定義は存在しないので
// これは推測ではなく事実だが、消さずに下げるだけに留める — 索引に入っている
// 以上、利用者が意図して入れた可能性を否定できないため。
func demoteNonSource(hits []DefHit) []DefHit {
	if len(hits) < 2 {
		return hits
	}
	src := make([]DefHit, 0, len(hits))
	var other []DefHit
	for _, h := range hits {
		// ソースの分類（srckind.go）に当たるもの。gtags が索引にする .java も残す
		if KindOf(h.File) != KindOther || strings.EqualFold(filepath.Ext(h.File), ".java") {
			src = append(src, h)
		} else {
			other = append(other, h)
		}
	}
	if len(src) == 0 || len(other) == 0 {
		return hits
	}
	return append(src, other...)
}

// isDefinitionHit はヒットが「宣言」ではなく「定義（実態）」かを判定する。
func isDefinitionHit(h DefHit) bool {
	if h.Kind != "func" {
		return true // #define / struct / enum 等は常に定義
	}
	lines, _ := CachedLines(h.File)
	return isDefinitionHitLines(h, lines)
}

// isDefinitionHitLines は lines を直接受け取る isDefinitionHit の内部実装。テストから呼べる。
func isDefinitionHitLines(h DefHit, lines []string) bool {
	t := strings.TrimSpace(h.Text)
	tCode := stripLineComment(t)
	if strings.HasSuffix(tCode, ";") {
		return false // 行末が ; → 宣言
	}
	if strings.Contains(tCode, "{") {
		return true // { を含む → 定義
	}
	// 複数行シグネチャの場合: { か ; が出るまで最大20行スキャン
	if h.Line <= 0 || h.Line >= len(lines) {
		return true // 判定不能 → 定義扱い
	}
	for i := h.Line; i < len(lines) && i < h.Line+20; i++ {
		l := stripLineComment(strings.TrimSpace(lines[i]))
		if strings.HasPrefix(l, "{") || strings.Contains(l, "{") {
			return true // { が出た → 定義
		}
		if strings.HasSuffix(l, ";") {
			return false // ; が出た → 宣言
		}
	}
	return true // 判定不能 → 定義扱い
}

// タグキーワード文脈
//
// `struct autofs_dev_ioctl *param` の autofs_dev_ioctl は型であって、
// 同名の関数ではない。C は名前空間が分かれているので同名の別種が普通に共存する。
// 呼び出し側が直前のキーワードを渡してくれれば、その種別を先頭に寄せられる。

// implExts は実装ファイルの拡張子セット。
var implExts = map[string]bool{
	".c": true, ".cpp": true, ".cc": true, ".cxx": true, ".java": true,
}

// filterImplFiles は .c/.cpp 等の実装ファイルのヒットがあればヘッダを除外して返す。
//
// 「ヘッダは宣言、.c が実態」という前提は同じ種別の中でしか成り立たない。
// 例えば struct autofs_dev_ioctl（ヘッダ）と関数 autofs_dev_ioctl（.c）は
// 名前が同じだけの別物で、種別をまたいで比較するとヘッダ側の型が丸ごと消える。
func filterImplFiles(hits []DefHit) []DefHit {
	implByKind := map[string]bool{}
	for _, h := range hits {
		if implExts[strings.ToLower(filepath.Ext(h.File))] {
			implByKind[h.Kind] = true
		}
	}
	if len(implByKind) == 0 {
		return hits
	}
	var kept []DefHit
	for _, h := range hits {
		if implByKind[h.Kind] && !implExts[strings.ToLower(filepath.Ext(h.File))] {
			continue // その種別には実装ファイルの定義がある → ヘッダ側は宣言
		}
		kept = append(kept, h)
	}
	return kept
}

// reCallNameFirst は行の最初の `名前(` の名前。
var reCallNameFirst = regexp.MustCompile(`([A-Za-z_]\w*)\s*\(`)
