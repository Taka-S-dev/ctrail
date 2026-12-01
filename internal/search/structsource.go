package search

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// struct 本体からのメンバー抽出（ctags のメンバー表の補完）。
//
// ctags は `STACK_OF(EX_CALLBACK) *meth;` のようなマクロ生成の型や、匿名 union の
// 中身を取りこぼすことがある。そのとき表は空だが、struct の場所（ファイル:行）は
// 索引が知っているので、本体の { ... } を読んで宣言子の名前を拾う。
// 結果は struct 名でキャッシュする（同じ struct は何度も引かれる）。
// 同じタグ名の struct がツリーに何個もあること（別々のプログラムの "struct config"）
// があるので、定義ごとに持っておき、問い合わせ元に近いものを選ぶ。

// structBodyCache は struct 名ごとの、定義ごとのメンバー（ファイルの順）。
// tags を作り直すと定義の場所も中身も変わるので、索引の世代が変わったら捨てる。
// 世代を見ないと、索引の前に引いた空の結果をずっと返し続ける。
// 本体はソースから読むので、読んだファイルの印も控え、ソースだけを編集したとき
// （索引はそのまま）にも読み直す。
var structBodyCache = struct {
	sync.Mutex
	root string
	gen  uint64
	tags fileStamp
	m    map[string]structBodyEntry
}{m: map[string]structBodyEntry{}}

type structBodyEntry struct {
	defs []structDef
	deps []fileDep // 本体を読みにいったファイル（読めなかったもの・本体の無かったものも）
}

// fileDep は控えが読んだファイルと、読んだときの印。
type fileDep struct {
	path  string
	stamp fileStamp
}

// depsUnchanged は控えが読んだファイルがどれも変わっていないかを返す。
func depsUnchanged(deps []fileDep) bool {
	for _, d := range deps {
		if statStamp(d.path) != d.stamp {
			return false
		}
	}
	return true
}

// structDef は struct / union の定義1つと、その本体から読んだメンバー。
type structDef struct {
	file    string
	line    int // 定義の行（1 始まり）
	members []Member
}

// structDefsFromSource は root の索引で name（struct/union のタグ名）の定義を全部
// 見つけ、本体を読めたものをファイル名順に返す。
func structDefsFromSource(root, name string) []structDef {
	// 世代の印は少しの間使い回すので、前から引くたびに見ていた tags の印も見る（stat 1 回）。
	// 外で作り直した直後から新しい索引で答える
	gen, tags := IndexGen(root), statStamp(filepath.Join(root, "tags"))
	structBodyCache.Lock()
	if structBodyCache.root != root || structBodyCache.gen != gen || structBodyCache.tags != tags {
		structBodyCache.root = root
		structBodyCache.gen = gen
		structBodyCache.tags = tags
		structBodyCache.m = map[string]structBodyEntry{}
	}
	e, ok := structBodyCache.m[name]
	structBodyCache.Unlock()
	if ok && depsUnchanged(e.deps) {
		return e.defs
	}

	var defs []structDef
	var deps []fileDep
	if hits, err := CtagsFindDefinitions(name, root); err == nil {
		for _, h := range hits {
			if h.Kind != "struct" && h.Kind != "union" {
				continue
			}
			// 印は読む前に取る（読んでいる間に書き換わったら、次に読み直す）
			deps = append(deps, fileDep{path: h.File, stamp: statStamp(h.File)})
			lines, err := readFileLines(h.File)
			if err != nil {
				continue
			}
			if ms := parseStructBody(lines, h.Line); len(ms) > 0 {
				defs = append(defs, structDef{file: h.File, line: h.Line, members: ms})
			}
		}
	}
	sort.SliceStable(defs, func(i, j int) bool { return defs[i].file < defs[j].file })
	structBodyCache.Lock()
	// 引いている間に索引が変わっていたら控えない（新しい世代に古い答えを残さない）
	if structBodyCache.root == root && structBodyCache.gen == gen && structBodyCache.tags == tags {
		structBodyCache.m[name] = structBodyEntry{defs: defs, deps: deps}
	}
	structBodyCache.Unlock()
	return defs
}

// structMembersFromSource は name の本体から読んだメンバーを返す。見つからなければ nil。
// 同名の定義が複数あれば、near（問い合わせ元のファイル、空なら見ない）に近いものを選ぶ。
// ambiguous は、中身の違う定義が複数あって近さで決められなかったこと（そのときは
// ファイル名順の先頭を返す）。
func structMembersFromSource(root, name, near string) (members []Member, ambiguous bool) {
	defs := structDefsFromSource(root, name)
	if len(defs) == 0 {
		return nil, false
	}
	distinct := false
	for _, d := range defs[1:] {
		if !sameMemberNames(d.members, defs[0].members) {
			distinct = true
			break
		}
	}
	if !distinct {
		return defs[0].members, false
	}
	if near == "" {
		return defs[0].members, true
	}
	nearDir := filepath.ToSlash(filepath.Dir(near))
	best, bestShared, tie := 0, -1, false
	for i, d := range defs {
		sh := sharedDirDepth(nearDir, filepath.ToSlash(filepath.Dir(d.file)))
		switch {
		case sh > bestShared:
			best, bestShared, tie = i, sh, false
		case sh == bestShared && !sameMemberNames(d.members, defs[best].members):
			tie = true
		}
	}
	return defs[best].members, tie
}

func sameMemberNames(a, b []Member) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name {
			return false
		}
	}
	return true
}

// 関数ポインタメンバー: void (*name)(...)
var reFuncPtrMember = regexp.MustCompile(`\(\s*\*\s*([A-Za-z_]\w*)\s*\)`)

// 普通の宣言子: 末尾の識別子（配列・ビットフィールドは後ろに付く）
var reLastDeclarator = regexp.MustCompile(`([A-Za-z_]\w*)\s*(?:\[[^\]]*\]\s*)*(?::\s*\d+\s*)?$`)

// parseStructBody は defLine（1-indexed）から始まる struct/union 定義の本体を読み、
// メンバー名と型文字列を返す。コメント・文字列は落とした行で見る。
// 入れ子の匿名 struct/union の中身もメンバーとして拾う（C ではそのまま触れるため）。
// 名前付きの入れ子は本来そのメンバー名で触るべきだが、区別せず拾う（取りこぼす
// より候補が少し多い方が害が小さい）。
func parseStructBody(lines []string, defLine int) []Member {
	if defLine < 1 || defLine > len(lines) {
		return nil
	}
	code := codeOnlyLines(lines)
	var body strings.Builder
	depth := 0
	started := false
	for i := defLine - 1; i < len(code); i++ {
		for _, ch := range code[i] {
			switch ch {
			case '{':
				depth++
				if depth == 1 {
					started = true
					continue
				}
			case '}':
				depth--
				if started && depth == 0 {
					return membersFromBody(body.String())
				}
			}
			if started && depth >= 1 {
				body.WriteRune(ch)
			}
		}
		if started {
			body.WriteByte('\n')
		}
		if !started && i > defLine+5 {
			return nil // 定義行の近くに { が無い（前方宣言など）
		}
	}
	return nil
}

func membersFromBody(body string) []Member {
	var out []Member
	// 入れ子ブロックの中身も同じ平面で見る: { と } を ; に置き換えて文に割る
	flat := strings.NewReplacer("{", ";", "}", ";").Replace(body)
	for _, stmt := range strings.Split(flat, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		// 匿名 struct/union の開始 "union" / "struct name" だけの断片は読み飛ばす
		if stmt == "struct" || stmt == "union" || strings.HasPrefix(stmt, "struct ") && !strings.ContainsAny(stmt, "*;") && len(strings.Fields(stmt)) == 2 {
			continue
		}
		// 宣言子がカンマ区切りで並ぶことがある: int a, b;
		typ := ""
		for k, piece := range splitTopLevelCommas(stmt) {
			piece = strings.TrimSpace(stripTrailingAttrs(piece))
			if m := reFuncPtrMember.FindStringSubmatch(piece); m != nil {
				out = append(out, Member{Name: m[1], Type: strings.TrimSpace(strings.Replace(piece, m[0], "(*)", 1))})
				continue
			}
			m := reLastDeclarator.FindStringSubmatch(piece)
			if m == nil {
				continue
			}
			name := m[1]
			if k == 0 {
				typ = strings.TrimSpace(strings.TrimSuffix(piece[:len(piece)-len(m[0])], " "))
				// "unsigned char *" のように名前の直前の * は型側に残す
			}
			if isCKeyword(name) {
				continue
			}
			out = append(out, Member{Name: name, Type: typ})
		}
	}
	return out
}

var cKeywords = map[string]bool{
	"struct": true, "union": true, "enum": true, "const": true, "volatile": true,
	"unsigned": true, "signed": true, "int": true, "char": true, "long": true, "short": true,
	"void": true, "float": true, "double": true, "static": true, "extern": true, "typedef": true,
}

func isCKeyword(s string) bool { return cKeywords[s] }
