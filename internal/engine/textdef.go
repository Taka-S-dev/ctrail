package engine

import (
	"context"
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 索引（gtags と ctags）の両方が読み落とす定義を、ソースを読んで拾う。
//
//	static DEF_SCSI_QCMD(bfad_im_queuecommand)
//
//	void
//	bfad_rport_online_wait(struct bfad_s *bfad)
//	{
//
// ; の無いマクロの呼び出しの次の関数は、索引ではマクロの呼び出しの一部に読まれて消える。
// マクロの呼び出しが作る関数（bfad_im_queuecommand）も、索引には名前が無い。どちらも
// 名前そのものは索引の参照（gtags の -s）に出てくるので、その行のファイルだけを C の
// 読み方で読む（ツリー全体の走査はしない）。

// kindMacroUse は、名前を作るマクロの呼び出しの行の種類。
const kindMacroUse = "macro_use"

// textDefFiles は読むファイルの数の上限（参照の多い名前で遅くならないように）。
const textDefFiles = 40

// reMacroMakes は関数の外で、名前を引数にマクロを呼んでいる行（`static DEF_SCSI_QCMD(f)`、
// `DEFINE_MUTEX(m);`）。マクロの名前は大文字だけ。
var reMacroMakes = regexp.MustCompile(`^\s*(?:(?:static|extern|inline|const)\s+)*([A-Z_][A-Z0-9_]*)\s*\(\s*([A-Za-z_]\w*)\s*[,)]`)

// macroMaking は text が関数の外で word を引数にマクロを呼んでいる行なら、そのマクロの
// 名前を返す。名前を書き出すだけのマクロ（EXPORT_SYMBOL）は作るのではないので除く。
func macroMaking(text, word string) string {
	m := reMacroMakes.FindStringSubmatch(text)
	if m == nil || m[2] != word || reExportMacro.MatchString(m[1]) {
		return ""
	}
	return m[1]
}

// textDefs は、索引の参照に出てくる word の行のうち、関数の定義の見出しの行と、関数の外で
// word を作るマクロの呼び出しの行を返す。索引が無いか引けなければ空。
func (e *Engine) textDefs(ctx context.Context, word string) []search.DefHit {
	// 索引に定義が無い名前なので、定義のある名前の参照（-r）は引かない
	refs, ok := search.GtagsSymbolLines(ctx, word, e.Root)
	if !ok || len(refs) == 0 {
		return nil
	}
	byFile := map[string][]int{}
	var files []string
	for _, h := range refs {
		if _, seen := byFile[h.File]; !seen {
			files = append(files, h.File)
		}
		byFile[h.File] = append(byFile[h.File], h.Line)
	}
	if len(files) > textDefFiles {
		files = files[:textDefFiles]
	}
	var out []search.DefHit
	for _, f := range files {
		if ctx.Err() != nil {
			return nil
		}
		abs := e.Abs(f)
		lines, err := search.CachedLines(abs)
		if err != nil {
			continue
		}
		rs := search.CachedFunctionRanges(abs)
		var code []string
		for _, ln := range byFile[f] {
			if ln < 1 || ln > len(lines) {
				continue
			}
			var in *search.FuncRange
			for i := range rs {
				if rs[i].Start <= ln && ln <= rs[i].End {
					in = &rs[i]
				}
			}
			// 見出しの行か（本体の { より前）。本体の中の再帰の呼び出しは定義ではない
			head := in == nil
			if in != nil {
				if code == nil {
					code = search.CodeLines(lines)
				}
				bo := search.BodyOpenLine(code, in.Start, in.End)
				w := strings.Index(code[ln-1], word)
				head = w >= 0 && (ln < bo || ln == bo && strings.Index(code[ln-1], "{") > w)
			}
			if !head {
				continue
			}
			text := strings.TrimSpace(lines[ln-1])
			switch {
			case in != nil && in.Name == word && !in.Table && !in.Grammar:
				out = append(out, search.DefHit{File: abs, Line: ln, Text: text, Kind: "func"})
			case macroMaking(text, word) != "":
				// 関数とは限らない（DEFINE_MUTEX(m) は変数を作る）。種類は macro_use
				out = append(out, search.DefHit{File: abs, Line: ln, Text: text, Kind: kindMacroUse})
			}
		}
	}
	return out
}
