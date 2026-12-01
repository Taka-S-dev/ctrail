package engine

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 使われていない外部リンケージの関数（unused --global）。static でない関数はどのファイル
// からでも呼べるので、ツリー全体の参照を見る。名前ごとに参照を引くと数千の関数で何分も
// かかるので、参照の索引を 1 回だけ読み、関数の名前の出現の行を全部まとめて取る。
// 出現のうち、自分の本体の中（再帰）とプロトタイプ宣言は使っている内に入らない。
//
// 文字に名前が出なくても使われる関数は外すか「たぶん」にする:
//   - main などの入口、constructor / destructor の属性: 外す
//   - 名前を書き出すリスト（.def .map .num .sym .exports、exports.txt）と、データの表
//     （.dat。postgres の pg_proc.dat が SQL の関数を C の名前で持つ）にある名前: 外す
//   - 定義に書き出しの印（__declspec(dllexport)、visibility("default")、PGDLLEXPORT）: 外す
//   - ライブラリの API と印を付けたヘッダーの宣言（FOO_API、FOO_EXPORT など）: たぶん
//   - 関数形のマクロで書いた定義（名前がマクロの名前になる）: 外す
//   - アセンブリやリンカースクリプトに名前がある、## で名前を組み立てるマクロがある、
//     文字列の中に名前がある、weak の定義、ツリーに無いヘッダー（生成物）を取り込むファイル: たぶん

const (
	reasonEntry    = "entry point (main and the like)"
	reasonCtor     = "constructor or destructor attribute"
	reasonList     = "named in an export list or data file"
	reasonExported = "marked for export in its definition"
	reasonMacro    = "written with a function-like macro (the real name is an argument)"
)

var (
	entryNames = map[string]bool{"main": true, "wmain": true, "WinMain": true, "wWinMain": true, "DllMain": true, "_start": true}
	// 書き出しの印。定義の行か、宣言の行に書く
	reExportMark = regexp.MustCompile(`__declspec\s*\(\s*dllexport\s*\)|visibility\s*\(\s*"default"\s*\)|\bPGDLLEXPORT\b`)
	// ライブラリの API の印（OPENSSL_EXPORT、PNG_API、XML_PUBLIC など）
	reAPIMark  = regexp.MustCompile(`\b[A-Z][A-Z0-9_]*_(API|EXPORT|EXPORTS|PUBLIC|PUBLIC_API|DECLSPEC)\b|__declspec\s*\(\s*dllimport\s*\)`)
	reCtorMark = regexp.MustCompile(`__attribute__\s*\(\(\s*(constructor|destructor)\b`)
	reWeakMark = regexp.MustCompile(`\b__weak\b|__attribute__\s*\(\(\s*weak\b|#\s*pragma\s+weak\b`)
)

// 名前を書き出すリストと、関数を名前で持つデータの表
const exportListGlob = "*.def,*.map,*.num,*.sym,*.exports,*exports.txt,*.dat"

// アセンブリ、リンカースクリプト、コードを作る元（ASN.1 の定義）。呼んでいるかもしれないが、索引には入らない
const asmGlob = "*.S,*.s,*.asm,*.lds,*.ld,*.asn1"

// globalCand は外部リンケージの関数の定義 1 つ。
type globalCand struct {
	name, file string // file は root からの相対
	line       int    // 名前の行
	start, end int
	sig        string // 定義の頭（戻り値の型から名前の行まで）
}

func (e *Engine) unusedGlobal(ctx context.Context, res *UnusedResult, files []string) error {
	t0 := time.Now()
	res.Global = true
	res.Excluded = map[string]int{}
	deadline := time.Now().Add(unusedBudget)
	pastes := e.startPasteScan(ctx)
	// ファイルごとの関数の一覧は互いに依らないので、コアの数だけ並べて読む
	type perFile struct {
		cands    []globalCand
		excluded []string
		done     bool
	}
	per := make([]perFile, len(files))
	parallelEach(len(files), func(i int) bool {
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false
		}
		f := files[i]
		pf := &per[i]
		pf.done = true
		lines, err := search.CachedLines(f)
		if err != nil {
			return true
		}
		for _, fr := range search.CachedFunctionRanges(f) {
			// C++ のメソッド（A::f）は名前だけでは参照と結べない
			if fr.Table || strings.ContainsAny(fr.Name, ":~") {
				continue
			}
			nl := signatureNameLine(lines, fr)
			if isStaticIn(lines, nl) {
				continue
			}
			sig := strings.Join(lines[fr.Start-1:nl], " ")
			switch {
			case entryNames[fr.Name]:
				pf.excluded = append(pf.excluded, reasonEntry)
				continue
			case reCtorMark.MatchString(sig):
				pf.excluded = append(pf.excluded, reasonCtor)
				continue
			case reExportMark.MatchString(sig):
				pf.excluded = append(pf.excluded, reasonExported)
				continue
			}
			pf.cands = append(pf.cands, globalCand{name: fr.Name, file: e.Rel(f), line: nl, start: fr.Start, end: fr.End, sig: sig})
		}
		return true
	})
	var cands []globalCand
	for _, pf := range per {
		if !pf.done {
			res.Truncated = true
			continue
		}
		res.Files++
		cands = append(cands, pf.cands...)
		for _, r := range pf.excluded {
			res.Excluded[r]++
		}
	}
	res.Candidates = len(cands)
	if len(cands) == 0 {
		return nil
	}
	names := map[string]bool{}
	for _, c := range cands {
		names[c.name] = true
	}
	refs, err := search.RefLinesOf(ctx, e.Root, names)
	if err != nil {
		return err
	}
	// 同じ名前の定義（#ifdef で分けた 2 つ、別のプログラムの同じ名前）の本体は、どれも自分の本体とみなす
	bodies := map[string][]globalCand{}
	for _, c := range cands {
		bodies[c.name] = append(bodies[c.name], c)
	}
	var left []globalCand
	protoAt := map[string][]search.RefLine{} // 名前 → プロトタイプ宣言の行（API の印を見る）
	// 参照の行を読むのも候補ごとに並べる。CodeLines はファイルごとに 1 回だけ作る
	codes := &codeLinesMemo{m: map[string][]string{}}
	usedBy := make([]bool, len(cands))
	protosBy := make([][]search.RefLine, len(cands))
	parallelEach(len(cands), func(i int) bool {
		c := cands[i]
		usedBy[i], protosBy[i] = e.globalUsed(c, bodies[c.name], refs[c.name], codes)
		return true
	})
	for i, c := range cands {
		if usedBy[i] {
			continue
		}
		protoAt[c.name] = protosBy[i]
		left = append(left, c)
	}
	// 書き出しのリストとデータの表、アセンブリにある名前を、それぞれ 1 回の検索で引く（同時に）
	var listed, inAsm map[string]bool
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); listed = e.namesInFiles(ctx, left, exportListGlob) }()
	go func() { defer wg.Done(); inAsm = e.namesInFiles(ctx, left, asmGlob) }()
	wg.Wait()
	missing := map[string]string{} // ファイル → 取り込んでいるのにツリーに無いヘッダー
	for _, c := range left {
		if listed[c.name] {
			res.Excluded[reasonList]++
			continue
		}
		// `BPF_CALL_2(name, ...)` のように、関数形のマクロで書いた定義はマクロの名前で並ぶ。
		// 本当の関数の名前はマクロの引数なので、ここでは判断しない
		if _, ok := funcLikeDefine(c.name, e.indexDefs(ctx, c.name)); ok {
			res.Excluded[reasonMacro]++
			continue
		}
		u := UnusedFunc{Func: c.name, File: c.file, Line: c.line}
		if _, seen := missing[c.file]; !seen {
			missing[c.file] = e.missingInclude(c.file)
		}
		switch {
		case inAsm[c.name]:
			u.Maybe = "named in an assembly, linker-script or code-generator input file"
		case reWeakMark.MatchString(c.sig):
			u.Maybe = "weak definition"
		case missing[c.file] != "":
			u.Maybe = "the file includes " + missing[c.file] + ", which is not in the tree (generated code may call it)"
		}
		if u.Maybe == "" {
			if h := apiHeader(e, protoAt[c.name]); h != "" {
				u.Maybe = "declared as library API in " + h
			}
		}
		if u.Maybe == "" && namedInString(e.Abs(c.file), c.name) {
			u.Maybe = "named inside a string (alias, asm or a lookup by name?)"
		}
		res.Funcs = append(res.Funcs, u)
	}
	e.markPastedNames(ctx, pastes, res.Funcs, false)
	e.markCompiledOut(ctx, res.Funcs)
	res.Elapsed = time.Since(t0).Round(time.Millisecond).String()
	return nil
}

// globalUsed は c が使われているか。refs は参照の索引にある c の名前の出現。使っていない
// ときは、出現のうちプロトタイプ宣言だったものを返す。
func (e *Engine) globalUsed(c globalCand, same []globalCand, refs []search.RefLine, codes *codeLinesMemo) (bool, []search.RefLine) {
	reName := regexp.MustCompile(`\b` + regexp.QuoteMeta(c.name) + `\b`)
	reProto := regexp.MustCompile(`\b` + regexp.QuoteMeta(c.name) + `\s*\([^{;]*;\s*$`)
	var protos []search.RefLine
	for _, r := range refs {
		inBody := false
		for _, s := range same {
			if s.file == r.File && s.start <= r.Line && r.Line <= s.end {
				inBody = true
				break
			}
		}
		if inBody {
			continue
		}
		abs := r.Abs // 索引の欄からのパスは RefLinesOf がツリーの中か確かめている
		lines, err := search.CachedLines(abs)
		if err != nil || r.Line < 1 || r.Line > len(lines) {
			continue
		}
		code := codes.get(abs, lines)
		l := code[r.Line-1]
		loc := reName.FindStringIndex(l)
		if loc == nil {
			// CodeLines は #define の行を空にする。マクロの本体の中の使用は使用
			if inDefine(lines, r.Line) {
				return true, nil
			}
			continue // コメント・#if 0 の中
		}
		// 同じ名前の構造体のタグ（`struct name x;`）やメンバーの名前は、関数の使用ではない
		if search.NotFunctionUse(l, c.name, !inFuncRanges(search.CachedFunctionRanges(abs), r.Line)) {
			continue
		}
		joined := l
		for k := r.Line; k < len(code) && k < r.Line+5 && !strings.ContainsAny(joined, ";{"); k++ {
			joined += " " + code[k]
		}
		if reProto.MatchString(joined) && !strings.ContainsAny(l[:loc[0]], "(=,") &&
			!inFuncRanges(search.CachedFunctionRanges(abs), r.Line) {
			protos = append(protos, r)
			continue
		}
		return true, nil
	}
	return false, protos
}

// codeLinesMemo はファイル → CodeLines の控え（1 回の問い合わせの中だけ、並べて使う）。
type codeLinesMemo struct {
	mu sync.Mutex
	m  map[string][]string
}

func (c *codeLinesMemo) get(abs string, lines []string) []string {
	c.mu.Lock()
	code, ok := c.m[abs]
	c.mu.Unlock()
	if ok && len(code) == len(lines) {
		return code
	}
	code = search.CodeLines(lines)
	c.mu.Lock()
	c.m[abs] = code
	c.mu.Unlock()
	return code
}

// namesInFiles は cands の名前のうち、glob に合うファイルに語として出てくるもの。
func (e *Engine) namesInFiles(ctx context.Context, cands []globalCand, glob string) map[string]bool {
	out := map[string]bool{}
	if len(cands) == 0 {
		return out
	}
	seen := map[string]bool{}
	var alts []string
	for _, c := range cands {
		if !seen[c.name] {
			seen[c.name] = true
			alts = append(alts, regexp.QuoteMeta(c.name))
		}
	}
	sort.Strings(alts)
	// 名前を 1 つの選択肢に全部並べると、数千で rg の正規表現の大きさの上限を超えて
	// 何も返らない。数百ずつに分けて引く
	const chunk = 300
	for i := 0; i < len(alts); i += chunk {
		part := alts[i:min(i+chunk, len(alts))]
		ms, err := search.Search(ctx, search.Options{
			Pattern: `\b(` + strings.Join(part, "|") + `)\b`, Dir: e.Root, Regex: true, CaseSensitive: true,
			FileGlob: glob, ContextLines: -1,
		})
		if err != nil {
			continue
		}
		for _, m := range ms {
			for _, w := range reIdentWord.FindAllString(m.Text, -1) {
				if seen[w] {
					out[w] = true
				}
			}
		}
	}
	return out
}

// apiHeader は、プロトタイプ宣言のうちヘッダーにあって API の印が付いたものの、ヘッダーの名前。
func apiHeader(e *Engine, protos []search.RefLine) string {
	for _, p := range protos {
		if !isHeader(p.File) {
			continue
		}
		lines, err := search.CachedLines(p.Abs)
		if err != nil || p.Line > len(lines) {
			continue
		}
		// 印は前の行に分かれていることがある（`PNG_EXPORT(int)` / `png_foo(...)`）
		text := lines[p.Line-1]
		if p.Line > 1 {
			text = lines[p.Line-2] + " " + text
		}
		if reAPIMark.MatchString(text) || reExportMark.MatchString(text) {
			return p.File
		}
	}
	return ""
}

// namedInString は abs の文字列の中に name が出てくるか。
func namedInString(abs, name string) bool {
	lines, err := search.CachedLines(abs)
	if err != nil {
		return false
	}
	re := regexp.MustCompile(`"[^"]*\b` + regexp.QuoteMeta(name) + `\b[^"]*"`)
	for _, l := range lines {
		if re.MatchString(l) {
			return true
		}
	}
	return false
}

// missingInclude は rel が "..." で取り込んでいるのに、ツリーのどこにも無いヘッダーでない
// ファイルの名前（ビルドが作るコード）。無ければ空。
func (e *Engine) missingInclude(rel string) string {
	nodes, err := search.GetFileIncludes(e.Abs(rel), e.Root)
	if err != nil {
		return ""
	}
	lines, _ := search.CachedLines(e.Abs(rel))
	quoted := map[string]bool{}
	for _, l := range lines {
		if m := reIncludeSrc.FindStringSubmatch(l); m != nil {
			quoted[filepath.Base(m[1])] = true
		}
	}
	for _, n := range nodes {
		// ヘッダーは宣言を並べるだけのことが多い（postgres の fmgroids.h）。呼び出しを持つのは
		// 取り込まれるコード（.c、.inc）
		if !quoted[filepath.Base(n.ID)] || isHeader(n.ID) {
			continue
		}
		if abs, ok := search.TreeFilePath(e.Root, n.ID); ok {
			if _, err := os.Stat(abs); err == nil {
				continue
			}
		}
		return filepath.Base(n.ID)
	}
	return ""
}
