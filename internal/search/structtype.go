package search

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 式や型名を struct / union の名前まで辿る。AST は持たず、索引の型の表と軽い構文の
// 見立てで引く: 型は「囲む関数内の宣言 → グローバル変数表」で引き、typedef を実体まで
// 辿って struct のメンバー表を引く。解決できないときは黙って空を返す（間違った型を
// 答えるくらいなら答えない）。

// VariableStructInText は content の line 行目で見える変数 name の型を
// struct / union の名前まで辿る（"SSL *s" → typedef → "ssl_st"）。
// 索引の型表で解けないときは、その行までの宣言文 `struct X *name` を字面で探す。
// 字面にあるものしか返さないので推定は含まない。
func VariableStructInText(root, content string, line int, name string) (string, bool) {
	syms := typeSymbols(root)
	lines := splitLines(content)
	if typ, _, ok := variableType(syms, lines, line, name); ok {
		if owner, ok := resolveStruct(syms, typ); ok {
			return owner, true
		}
	}
	re := regexp.MustCompile(`\b(?:struct|union)\s+([A-Za-z_]\w*)\s*\**\s*\b` + regexp.QuoteMeta(name) + `\b\s*[;,=)\[]`)
	if line > len(lines) {
		line = len(lines)
	}
	for i := line - 1; i >= 0; i-- {
		if m := re.FindStringSubmatch(lines[i]); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// ChainStructInText は `file->f_op` のような式（変数名とメンバ名の列）の末尾の型を
// struct / union の名前まで辿る。`file` の型 → そのメンバ `f_op` の型 → struct 名。
// メンバの型は ctags の表かソースの struct 本体から読む。
func ChainStructInText(root, content string, line int, chain []string) (string, bool) {
	if len(chain) == 0 {
		return "", false
	}
	syms := typeSymbols(root)
	lines := splitLines(content)
	if typ, _, ok := resolveChainType(syms, root, lines, line, chain); ok {
		if owner, ok := resolveStruct(syms, typ); ok {
			return owner, true
		}
	}
	// 索引の型表で解けないとき（tags が無い、サイドカーの読み込み中）は字面で辿る:
	// 宣言文 `struct file *file` → struct file の本体にある `f_op` の型 → その struct
	owner, ok := VariableStructInText(root, content, line, chain[0])
	if !ok {
		return "", false
	}
	for _, member := range chain[1:] {
		next := ""
		if m, found := memberNamed(syms, root, owner, member); found {
			next = m.Type
		}
		if next == "" {
			return "", false
		}
		if owner, ok = resolveStruct(syms, next); !ok {
			return "", false
		}
	}
	return owner, true
}

// ResolveStructName は型名（typedef 名や "struct x"）を struct / union の名前に辿る。
func ResolveStructName(root, typ string) (string, bool) {
	return resolveStruct(typeSymbols(root), strings.TrimSpace(typ))
}

// StructMembers は型名（typedef 名・"struct x"・タグ名）を struct / union まで辿り、
// その名前とメンバー（名前と型）を返す。メンバーは ctags の表から、無ければ
// ソースの本体から読む。辿れなければ ok=false。
func StructMembers(root, typ string) (owner string, members []Member, ok bool) {
	syms := typeSymbols(root)
	typ = strings.TrimSpace(typ)
	if owner, ok = resolveStruct(syms, typ); !ok {
		// タグ名そのもの（`ssl_st`）は型表に typedef として無くても struct の名前
		owner = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(typ, "struct "), "union "))
	}
	members = membersOf(syms, root, owner)
	return owner, members, len(members) > 0
}

// StructMembersInOrder は struct / union の本体を読み、メンバーを書かれた順に返す。
// 位置で並べた初期化子（`{ f, g }`）の何番目がどのメンバーかを決めるのに使う。
// ctags の表は名前順なので使えない。
// 同じタグ名の定義が複数あれば near（問い合わせ元のファイルの絶対パス、空なら見ない）に
// 近いものを使う。ambiguous は、中身の違う定義のどれか決められなかったこと。
func StructMembersInOrder(root, owner, near string) (members []Member, ambiguous bool) {
	return structMembersFromSource(root, owner, near)
}

// StructAliases は struct / union の owner を指す型の名前を返す（typedef 名と
// "struct owner"）。その型で宣言された表を探すのに使う。
func StructAliases(root, owner string) []string {
	syms := typeSymbols(root)
	kind := "struct"
	out := []string{}
	seen := map[string]bool{}
	for name := range syms.Typedefs {
		if o, ok := resolveStruct(syms, name); ok && o == owner && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if structTagIsUnion(syms, root, owner) {
		kind = "union"
	}
	out = append(out, kind+" "+owner)
	if !seen[owner] {
		// タグ名と同じ名前の typedef が無くても、C++ ではタグ名だけで型になる
		out = append(out, owner)
	}
	return out
}

// structTagIsUnion は owner が union のタグかを返す。ctags の kind で決める
// （typedef の無い `union X { ... };` も、`typedef union vv {...} vv_t;` のように
// typedef 名がタグ名と違う形もある）。索引に無ければ owner を指す typedef の型を見る。
func structTagIsUnion(syms SymbolsByKind, root, owner string) bool {
	if hits, err := CtagsFindDefinitions(owner, root); err == nil {
		sawStruct, sawUnion := false, false
		for _, h := range hits {
			switch h.Kind {
			case "struct":
				sawStruct = true
			case "union":
				sawUnion = true
			}
		}
		if sawStruct || sawUnion {
			return sawUnion && !sawStruct
		}
	}
	for _, t := range syms.Typedefs {
		n := normalizeType(t)
		if strings.HasPrefix(n, "union ") && innermostScope(strings.TrimPrefix(n, "union ")) == owner {
			return true
		}
	}
	return false
}

// StructsWithMember は member という名前のメンバーを持つ struct / union の名前を返す
// （ctags の表から）。名前が 1 つの struct にしか無ければ、`.m = f` の表の型が宣言から
// 読めなくても（マクロで宣言した表）、型はそれに決まる。
func StructsWithMember(root, member string) []string {
	out, _ := StructsWithMemberReady(root, member)
	return out
}

// StructsWithMemberReady は StructsWithMember に、ctags の表を読めたかを添えて返す。
// 読めていないときの空は「持つ struct が無い」という答えではない（控えてはいけない）。
func StructsWithMemberReady(root, member string) ([]string, bool) {
	syms, ready := typeSymbolsReady(root)
	var out []string
	for owner, ms := range syms.Members {
		for _, m := range ms {
			if m.Name == member {
				out = append(out, owner)
				break
			}
		}
	}
	return out, ready
}

// typeSymbols は ctags の型の表（typedef・struct のメンバー・グローバル変数）を返す。
// 読み込み中なら少し待ち、間に合わなければ空の表を返す。
func typeSymbols(root string) SymbolsByKind {
	syms, _ := typeSymbolsReady(root)
	return syms
}

// typeSymbolsReady は typeSymbols に、表を読めたか（false は読み込み中か
// 失敗で、空の表は「無い」という答えではない）を添えて返す。
func typeSymbolsReady(root string) (SymbolsByKind, bool) {
	CtagsMacroWarmup(root)
	deadline := time.Now().Add(2 * time.Second)
	for {
		st := CtagsMacroNames(root)
		if st.Ready {
			return st.Symbols, true
		}
		if !st.Loading || time.Now().After(deadline) {
			return SymbolsByKind{}, false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func readFileLines(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return splitLines(string(b)), nil
}

func splitLines(s string) []string {
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

var reIndex = regexp.MustCompile(`\[[^\]]*\]`)

// ---- 型解決 ----

// resolveChainType は chain（先頭が変数名、以降がメンバー名）の末尾の型と、
// それがポインタかを返す。
func resolveChainType(syms SymbolsByKind, root string, lines []string, line int, chain []string) (typ string, isPtr bool, ok bool) {
	if len(chain) == 0 {
		return "", false, false
	}
	typ, isPtr, ok = variableType(syms, lines, line, chain[0])
	if !ok {
		return "", false, false
	}
	for _, member := range chain[1:] {
		owner, ok := resolveStruct(syms, typ)
		if !ok {
			return "", false, false
		}
		m, found := memberNamed(syms, root, owner, member)
		if !found {
			return "", false, false
		}
		typ = m.Type
		isPtr = strings.Contains(m.Type, "*")
	}
	return typ, isPtr, true
}

// membersOf は struct/union のメンバー表。索引の表が空なら（マクロ生成の型など
// ctags が拾えなかった場合）本体をソースから読む。root が空なら索引だけ。
// innermostScope は ctags の入れ子表記 `outer::inner` の末尾を返す。メンバ表の
// 鍵は直接の持ち主だけで引いている（無名 struct なら __anon<16進>）。
// 配列の宣言 `struct pcb_struct pcb_va[1]` の型は ctags が `struct pcb_struct[1]` と
// 記録するので、識別子の後ろは落とす（残すと索引に無い名前で引きに行く）。
func innermostScope(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndex(name, "::"); i >= 0 {
		name = name[i+2:]
	}
	end := 0
	for end < len(name) && (name[end] == '_' || name[end] >= '0' && name[end] <= '9' || name[end] >= 'a' && name[end] <= 'z' || name[end] >= 'A' && name[end] <= 'Z') {
		end++
	}
	return name[:end]
}

// memberNamed は owner のメンバー name を引く。索引の表は直接のメンバーだけを持ち、
// 名前の無い入れ子の struct / union（`union { const struct proc_ops *proc_ops; ... };`）の
// 中のメンバーは別の鍵（__anon...）に入るので、表に無ければ本体を平らに読んで探す。
func memberNamed(syms SymbolsByKind, root, owner, name string) (Member, bool) {
	for _, m := range membersOf(syms, root, owner) {
		if m.Name == name {
			return m, true
		}
	}
	if root == "" || len(syms.Members[owner]) == 0 {
		return Member{}, false // 表が空なら membersOf が既に本体を読んでいる
	}
	ms, _ := structMembersFromSource(root, owner, "")
	for _, m := range ms {
		if m.Name == name {
			return m, true
		}
	}
	return Member{}, false
}

// ChainTypeInText は chain（`s->m`）の型の文字列を返す（struct まで辿らない）。
// 関数ポインタのメンバーのように、struct でない型を言うために使う。
func ChainTypeInText(root, content string, line int, chain []string) (string, bool) {
	typ, _, ok := resolveChainType(typeSymbols(root), root, splitLines(content), line, chain)
	return typ, ok
}

// FuncPtrType は typ が関数ポインタの型（`int (*)(int)`、またはそれの typedef 名）かを返す。
// typedef なら、その名前（`PgAioHandleCallbackReport`）も返す。
func FuncPtrType(root, typ string) (named string, ok bool) {
	syms := typeSymbols(root)
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(typ), "const "))
	for depth := 0; depth < 10; depth++ {
		if strings.Contains(t, "(*") || strings.Contains(t, "( *") {
			return named, true
		}
		base := strings.TrimSpace(strings.TrimRight(t, "* "))
		next, found := syms.Typedefs[base]
		if !found {
			return "", false
		}
		if named == "" {
			named = base
		}
		t = strings.TrimSpace(next)
	}
	return "", false
}

func membersOf(syms SymbolsByKind, root, owner string) []Member {
	if ms := syms.Members[owner]; len(ms) > 0 {
		return ms
	}
	if root == "" {
		return nil
	}
	ms, _ := structMembersFromSource(root, owner, "")
	return ms
}

// variableType は name の型を、囲む関数の宣言 → グローバル変数表の順で引く。
func variableType(syms SymbolsByKind, lines []string, line int, name string) (typ string, isPtr bool, ok bool) {
	for _, d := range localDecls(syms, lines, line) {
		if d.name == name {
			typ, isPtr, ok = d.typ, d.ptr, true // 後の宣言が前を隠すので最後まで回す
		}
	}
	if ok {
		return typ, isPtr, true
	}
	if t, found := syms.Globals[name]; found {
		return t, strings.Contains(t, "*"), true
	}
	return "", false, false
}

// resolveStruct は型文字列を struct/union 名まで辿る。"SSL *" → typedef SSL →
// "struct ssl_st" → "ssl_st"。const や * は剥がす。typedef は深さ 10 まで。
func resolveStruct(syms SymbolsByKind, typ string) (string, bool) {
	for depth := 0; depth < 10; depth++ {
		t := normalizeType(typ)
		switch {
		case strings.HasPrefix(t, "struct "):
			return innermostScope(strings.TrimPrefix(t, "struct ")), true
		case strings.HasPrefix(t, "union "):
			return innermostScope(strings.TrimPrefix(t, "union ")), true
		}
		if _, isStruct := syms.Members[t]; isStruct {
			return t, true
		}
		// 表に無い struct 名（メンバーを ctags が拾えなかった等）でも、型名として
		// 索引にあれば struct 扱いで返し、メンバーは本体から読む側に任せる
		if _, isTypedef := syms.Typedefs[t]; !isTypedef && isKnownType(syms, t) && !builtinTypes[t] {
			return t, true
		}
		next, found := syms.Typedefs[t]
		if !found || next == typ {
			return "", false
		}
		typ = next
	}
	return "", false
}

var typeQualifiers = map[string]bool{"const": true, "volatile": true, "static": true, "register": true, "extern": true}

func normalizeType(t string) string {
	// 配列の変数の型を、ctags は `const OPS[]` と書く。要素の型で見る
	if i := strings.IndexByte(t, '['); i > 0 && !strings.Contains(t, "(") {
		t = t[:i]
	}
	t = strings.ReplaceAll(t, "*", " ")
	words := strings.Fields(t)
	out := words[:0]
	for _, w := range words {
		if !typeQualifiers[w] {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// ---- 宣言の見立て ----

type localDecl struct {
	name string
	typ  string
	ptr  bool
	line int // 宣言行（1-indexed）。引数はシグネチャ行。近さの順位付けに使う
}

var builtinTypes = map[string]bool{
	"int": true, "char": true, "short": true, "long": true, "float": true, "double": true,
	"void": true, "unsigned": true, "signed": true, "size_t": true, "ssize_t": true, "bool": true,
	"int8_t": true, "int16_t": true, "int32_t": true, "int64_t": true,
	"uint8_t": true, "uint16_t": true, "uint32_t": true, "uint64_t": true,
}

// 型の語が並んだあとに宣言子が続く文。型の最後の語が既知の型（索引の型名・typedef・
// 組み込み）であることを要求して、`return foo;` のような文を宣言と見誤らない。
var reDeclStmt = regexp.MustCompile(`^\s*((?:(?:const|volatile|static|register|unsigned|signed|struct|union|enum|extern)\s+)*[A-Za-z_]\w*)\s*(\**\s*[A-Za-z_][^;{}]*?)\s*;`)
var reDeclarator = regexp.MustCompile(`^\s*(\**)\s*([A-Za-z_]\w*)`)

// reDeclInitOpen は、行の中で ; が来ずに初期化子が次の行へ続く宣言 `T *name = ...`。
var reDeclInitOpen = regexp.MustCompile(`^\s*((?:(?:const|volatile|static|register|unsigned|signed|struct|union|enum)\s+)*[A-Za-z_]\w*)\s*(\**)\s*([A-Za-z_]\w*)\s*=[^=;][^;]*$`)

// reDeclListOpen は、宣言子の並びが , で終わって次の行へ続く宣言 `T a, *b,`。
var reDeclListOpen = regexp.MustCompile(`^\s*((?:(?:const|volatile|static|register|unsigned|signed|struct|union|enum)\s+)*[A-Za-z_]\w*)\s+(\**\s*[A-Za-z_]\w*(?:\s*,\s*\**\s*[A-Za-z_]\w*)*)\s*,\s*$`)

// LocalNameAt は absFile の line 行を囲む関数で、name が引数かローカル変数として宣言されて
// いるか（line 行まで）。メンバーと同じ名前のローカル（`lxid`）を、メンバーの名前を渡して
// いる出現と取り違えないために使う。
func LocalNameAt(root, absFile string, line int, name string) bool {
	lines, err := CachedLines(absFile)
	if err != nil {
		return false
	}
	for _, d := range localDecls(typeSymbols(root), lines, line) {
		if d.name == name {
			return true
		}
	}
	return false
}

// localDecls は line を囲む関数の引数とローカル宣言を返す（line 行まで）。
// 囲む関数が無ければ空。
func localDecls(syms SymbolsByKind, lines []string, line int) []localDecl {
	if len(lines) == 0 || line < 1 {
		return nil
	}
	code := codeOnlyLines(lines)
	spans := scanFuncSpans(code)
	span, ok := enclosingSpan(spans, line)
	if !ok {
		return nil
	}
	var decls []localDecl
	// 引数: シグネチャの ( ... ) を { まで集める
	sig := strings.Builder{}
	for i := span.Start - 1; i < len(code) && i < line; i++ {
		sig.WriteString(code[i])
		sig.WriteByte(' ')
		if strings.Contains(code[i], "{") {
			break
		}
	}
	if s := sig.String(); strings.Contains(s, "(") {
		params := s[strings.Index(s, "(")+1:]
		if end := strings.LastIndex(params, ")"); end >= 0 {
			params = params[:end]
		}
		for _, p := range splitTopLevelCommas(params) {
			if d, ok := paramDecl(syms, p); ok {
				d.line = span.Start
				decls = append(decls, d)
			}
		}
	}
	// 本体: 1行で完結する宣言文だけ見る（複数行の初期化子は追わない）
	end := line
	if span.End < end {
		end = span.End
	}
	for i := span.Start; i < end && i < len(code); i++ { // span.Start 行自体はシグネチャ
		m := reDeclStmt.FindStringSubmatch(code[i])
		if m == nil {
			// 初期化子が次の行へ続く宣言（`BufferDesc *buf = is_temp ?` の後ろに 2 行）は、
			// 宣言子 1 つだけを読む
			if d := reDeclInitOpen.FindStringSubmatch(code[i]); d != nil && isKnownType(syms, lastWord(strings.TrimSpace(d[1]))) {
				decls = append(decls, localDecl{name: d[3], typ: strings.TrimSpace(d[1]), ptr: d[2] != "", line: i + 1})
			}
			// 宣言子の並びが次の行へ続く宣言（`TransactionId xmin,` の次の行に `catalog_xmin;`）は、
			// この行の宣言子だけを読む
			if d := reDeclListOpen.FindStringSubmatch(code[i]); d != nil && isKnownType(syms, lastWord(strings.TrimSpace(d[1]))) {
				for _, piece := range splitTopLevelCommas(d[2]) {
					if dm := reDeclarator.FindStringSubmatch(piece); dm != nil {
						decls = append(decls, localDecl{name: dm[2], typ: strings.TrimSpace(d[1]), ptr: dm[1] != "", line: i + 1})
					}
				}
			}
			continue
		}
		typeWords := strings.TrimSpace(m[1])
		if !isKnownType(syms, lastWord(typeWords)) {
			continue
		}
		for _, piece := range splitTopLevelCommas(m[2]) {
			dm := reDeclarator.FindStringSubmatch(piece)
			if dm == nil {
				continue
			}
			decls = append(decls, localDecl{name: dm[2], typ: typeWords, ptr: dm[1] != "", line: i + 1})
		}
	}
	return decls
}

// rePtrQualifier は * の直後のポインタ修飾子（const / volatile / restrict 系）。
var rePtrQualifier = regexp.MustCompile(`\*\s*(?:const|volatile|restrict|__restrict__|__restrict)\b\s*`)

// paramDecl は "const SSL *s" / "size_t n" / "unsigned char *buf" を分解する。
func paramDecl(syms SymbolsByKind, p string) (localDecl, bool) {
	p = strings.TrimSpace(p)
	if p == "" || p == "void" || strings.Contains(p, "(") { // 関数ポインタ引数は見送る
		return localDecl{}, false
	}
	p = reIndex.ReplaceAllString(p, "")
	// * の後ろの修飾子（`struct foo *const c`, `char *restrict p`）はポインタ自身に付く
	// もので型名ではない。残すと型の最後の語が const になり、型を引けない
	for {
		q := rePtrQualifier.ReplaceAllString(p, "*")
		if q == p {
			break
		}
		p = q
	}
	// 末尾の識別子が名前、その前の * がポインタ、残りが型
	m := regexp.MustCompile(`^(.*?)\s*(\**)\s*([A-Za-z_]\w*)$`).FindStringSubmatch(p)
	if m == nil || strings.TrimSpace(m[1]) == "" {
		return localDecl{}, false
	}
	typ := strings.TrimSpace(m[1])
	if !isKnownType(syms, lastWord(typ)) {
		return localDecl{}, false
	}
	return localDecl{name: m[3], typ: typ, ptr: m[2] != ""}, true
}

func isKnownType(syms SymbolsByKind, word string) bool {
	if builtinTypes[word] {
		return true
	}
	if _, ok := syms.Typedefs[word]; ok {
		return true
	}
	if _, ok := syms.Members[word]; ok {
		return true
	}
	i := sort.SearchStrings(syms.Types, word)
	return i < len(syms.Types) && syms.Types[i] == word
}

func lastWord(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

// splitTopLevelCommas は括弧の外のカンマで分割する（初期化子の f(a, b) を割らない）。
func splitTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, s[start:])
}

// AnonStructPath は名前の無い struct / union（ctags の __anon<16進>）を、それを持つ型と
// メンバーの名前で言い直す（`PGPROC.vxid`）。入れ子なら外まで辿る。見つからなければ false。
func AnonStructPath(root, anon string) (string, bool) {
	syms := typeSymbols(root)
	path := ""
	for depth := 0; depth < 4 && strings.HasPrefix(anon, "__anon"); depth++ {
		found := false
		for owner, ms := range syms.Members {
			for _, m := range ms {
				if t, ok := resolveStruct(syms, m.Type); ok && t == anon {
					path = "." + m.Name + path
					anon, found = owner, true
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			return "", false
		}
	}
	if strings.HasPrefix(anon, "__anon") {
		return "", false
	}
	return anon + path, true
}
