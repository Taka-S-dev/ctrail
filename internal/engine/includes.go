package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ---- includes / includers ----

// IncludeLevel は1段ぶんのファイル（root からの相対）。
type IncludeLevel struct {
	Depth int      `json:"depth"`
	Files []string `json:"files"`
}

type IncludesResult struct {
	File    string         `json:"file"`
	Reverse bool           `json:"reverse,omitempty"` // true = このファイルを取り込んでいる側
	Levels  []IncludeLevel `json:"levels"`
	Total   int            `json:"total"`
	// Sources は逆向きのとき、届いた .c / .cpp などのファイルの数（変えたときに
	// コンパイルし直しになる翻訳単位）
	Sources   int  `json:"sources,omitempty"`
	Truncated bool `json:"truncated,omitempty"`
	// More は、段の上限で止めたときに、次の段で新しく見つかるファイルの数
	// （0 なら、そこで辿り切っている）
	More int    `json:"more,omitempty"`
	Hint string `json:"hint,omitempty"`
	// Guessed は、同じ名前のヘッダーがツリーに複数あり、取り込む側に近いものを選んだ
	// #include。コンパイラが使うのはビルドの -I の順で決まるので、To ではなく Others の
	// どれかのこともある（推測で結んだ段）
	Guessed []IncludeGuess `json:"guessed,omitempty"`
	// Count は数だけを答えること（--count）。Listed は Sources / Dir で絞ったときの、
	// 一覧に残したファイルの数。Filter はその絞り方の説明
	Count  bool   `json:"count_only,omitempty"`
	Listed int    `json:"listed,omitempty"`
	Filter string `json:"filter,omitempty"`
	// Links は辿った #include の組（From が To を取り込む）。グラフに描くためのもので、
	// JSON には出さない（段ごとの一覧と同じことを言う）
	Links []IncludeLink `json:"-"`
}

// IncludeGuess は近さで解決した #include 1 つ（From が To を取り込むとみなした）。
type IncludeGuess struct {
	From   string   `json:"from"`
	To     string   `json:"to"`
	Others []string `json:"others"` // 選ばなかった同じ名前のヘッダー
}

// IncludeLink は #include 1 つ（From が To を取り込む）。
type IncludeLink struct {
	From string
	To   string
}

const (
	includesMaxDepth = 6
	// includersMaxDepth は逆向きの段の上限。取り込み元は 1 回の走査で作った表から
	// 引くので、辿り切る（新しいファイルが出なくなる）まで進めても安い
	includersMaxDepth  = 30
	includesMaxFiles   = 3000
	includesTimeBudget = 30 * time.Second
	// includersMaxFiles は逆向きで辿るファイルの上限。表から引くだけなので、数えるのは
	// 安い（linux の spinlock.h で 2 万を超える）。一覧を出す数は表示の側で絞る
	includersMaxFiles = 50000
)

// IncludersOptions は includers の指定。Depth が 0 なら辿り切る（新しいファイルが出なく
// なるまで、上限 includersMaxDepth）。Sources は一覧を翻訳単位（.c / .cpp）だけに、Dir は
// その下のファイルだけにする（数は全体のまま）。Count は数だけを答える。
type IncludersOptions struct {
	File    string
	Depth   int
	Sources bool
	Dir     string
	Count   bool
}

// IncludersWith は Includers に一覧の絞り方を足したもの。
func (e *Engine) IncludersWith(ctx context.Context, o IncludersOptions) (IncludesResult, error) {
	res, err := e.walkIncludes(ctx, o.File, o.Depth, true)
	if err != nil {
		return res, err
	}
	res.Count = o.Count
	if !o.Sources && o.Dir == "" {
		return res, nil
	}
	scope := ""
	if o.Dir != "" {
		if scope, err = e.Dir(o.Dir); err != nil {
			return res, err
		}
	}
	var what []string
	if o.Sources {
		what = append(what, "source files")
	}
	if o.Dir != "" {
		what = append(what, "under "+e.Rel(scope))
	}
	res.Filter = strings.Join(what, " ")
	// 空になった段も残す（段の数は辿った深さのまま）
	for i, lv := range res.Levels {
		var keep []string
		for _, f := range lv.Files {
			if o.Sources && !isUnitFile(f) {
				continue
			}
			if scope != "" && !underDir(e.Abs(f), scope) {
				continue
			}
			keep = append(keep, f)
		}
		res.Listed += len(keep)
		if keep == nil {
			keep = []string{}
		}
		res.Levels[i].Files = keep
	}
	return res, nil
}

// isUnitFile は翻訳単位（.c / .cpp など）か。分類は search.KindOf に 1 つにまとめてある。
func isUnitFile(p string) bool { return search.KindOf(p) == search.KindUnit }

// Includes は file が #include しているファイルを、ツリーの中で解決できたものだけ
// 段ごとに並べる。<...> はツリーの中にあるものだけ。条件付きの #include も
// #if を評価せずに数える。
func (e *Engine) Includes(ctx context.Context, file string, depth int) (IncludesResult, error) {
	return e.walkIncludes(ctx, file, depth, false)
}

// Includers は file を #include しているファイルを段ごとに辿る（ヘッダーを変えたときに
// 届く所）。同じ名前の別のヘッダーを取り込んでいるだけのファイルは、取り込み先を
// 解決して外す。
func (e *Engine) Includers(ctx context.Context, file string, depth int) (IncludesResult, error) {
	return e.walkIncludes(ctx, file, depth, true)
}

func (e *Engine) walkIncludes(ctx context.Context, file string, depth int, reverse bool) (IncludesResult, error) {
	abs := e.Abs(file)
	if _, err := os.Stat(abs); err != nil {
		return IncludesResult{}, errors.New("no such file: " + file)
	}
	if depth <= 0 {
		depth = 1
		if reverse {
			// 取り込み元は表から引くので、辿り切っても安い（pg の htup_details.h で 6 段、1 秒）。
			// 途中で止めると「何がコンパイルし直しになるか」の答えが欠ける
			depth = includersMaxDepth
		}
	}
	maxFiles := includesMaxFiles
	if reverse {
		maxFiles = includersMaxFiles
	}
	if reverse {
		depth = clamp(depth, 1, includersMaxDepth)
	} else {
		depth = clamp(depth, 1, includesMaxDepth)
	}
	start := e.Rel(abs)
	res := IncludesResult{File: start, Reverse: reverse, Levels: []IncludeLevel{}}
	deadline := time.Now().Add(includesTimeBudget)
	seen := map[string]bool{start: true}
	frontier := []string{start}
	// 推測で結んだ #include。逆向きは表を作ったときに控えたものを引く
	var revGuesses map[string][]string
	if reverse {
		revGuesses, _ = search.IncludersGuesses(context.Background(), e.Root)
	}
	guessSeen := map[string]bool{}
	addGuess := func(from, to string, others []string) {
		if len(others) == 0 || guessSeen[from+"|"+to] {
			return
		}
		guessSeen[from+"|"+to] = true
		res.Guessed = append(res.Guessed, IncludeGuess{From: from, To: to, Others: others})
	}
	reachedDepth := false
	for d := 1; d <= depth && len(frontier) > 0; d++ {
		reachedDepth = d == depth
		var next []string
		for _, f := range frontier {
			if ctx.Err() != nil || time.Now().After(deadline) || res.Total >= maxFiles {
				res.Truncated = true
				break
			}
			var peers []string
			var fwdGuesses map[string][]string
			var err error
			if reverse {
				peers, err = e.includersOf(ctx, f)
			} else {
				peers, fwdGuesses, err = e.includesOf(f)
			}
			if err != nil {
				return res, err
			}
			for _, p := range peers {
				if reverse {
					res.Links = append(res.Links, IncludeLink{From: p, To: f})
					addGuess(p, f, revGuesses[search.IncluderGuessKey(f, p)])
				} else {
					res.Links = append(res.Links, IncludeLink{From: f, To: p})
					addGuess(f, p, fwdGuesses[p])
				}
				if seen[p] {
					continue
				}
				seen[p] = true
				next = append(next, p)
				res.Total++
				if reverse && isUnitFile(p) {
					res.Sources++
				}
			}
		}
		if len(next) == 0 {
			break
		}
		sort.Strings(next)
		res.Levels = append(res.Levels, IncludeLevel{Depth: d, Files: next})
		if res.Truncated {
			break
		}
		// .c は取り込まれる側にならないので、逆向きではそこで止める
		frontier = frontier[:0]
		for _, p := range next {
			if !reverse || !isUnitFile(p) {
				frontier = append(frontier, p)
			}
		}
	}
	// 段の上限で止めたとき、次の段に新しいファイルがあるかを見る。黙って止めると、
	// 3 段で 306 ファイルの答えが、実際は 341 ファイルあることに気づけない
	if reverse && reachedDepth && !res.Truncated && len(res.Levels) == depth {
		more := map[string]bool{}
		for _, f := range frontier {
			peers, err := e.includersOf(ctx, f)
			if err != nil {
				break
			}
			for _, p := range peers {
				if !seen[p] {
					more[p] = true
				}
			}
		}
		res.More = len(more)
	}
	sort.Slice(res.Guessed, func(i, j int) bool {
		if res.Guessed[i].From != res.Guessed[j].From {
			return res.Guessed[i].From < res.Guessed[j].From
		}
		return res.Guessed[i].To < res.Guessed[j].To
	})
	switch {
	case res.Truncated:
		res.Hint = "stopped early (" + strconv.Itoa(maxFiles) + " files or 30s), so this is a lower bound; lower --depth"
	case res.More > 0:
		res.Hint = "stopped at depth " + strconv.Itoa(depth) + " while new files were still appearing (" + strconv.Itoa(res.More) +
			" more at the next level); leave out --depth to walk until nothing new appears"
	case res.Total == 0 && reverse:
		res.Hint = "nothing includes " + start + " by name; it may be pulled in through a macro (#include FOO_H) or by the build's include path under another name"
	case res.Total == 0:
		res.Hint = "no #include of " + start + " resolves to a file inside the tree (system headers are left out)"
	}
	return res, nil
}

// includesOf は rel が取り込むファイル。guesses は近さで選んだもの（取り込み先 →
// 選ばなかった候補）。
func (e *Engine) includesOf(rel string) (out []string, guesses map[string][]string, err error) {
	nodes, err := search.GetFileIncludes(e.Abs(rel), e.Root)
	if err != nil {
		return nil, nil, err
	}
	out = make([]string, 0, len(nodes))
	for _, n := range nodes {
		// "..." は見つからなくても名前のまま返ってくる。ツリーに無いものは外す
		if _, err := os.Stat(e.Abs(n.ID)); err != nil {
			continue
		}
		id := filepath.ToSlash(n.ID)
		out = append(out, id)
		if n.Heuristic {
			if guesses == nil {
				guesses = map[string][]string{}
			}
			guesses[id] = n.Others
		}
	}
	return out, guesses, nil
}

// includersOf は rel を取り込んでいるファイル。名前で探してから、それぞれの
// 取り込み先を解決して rel そのものを指すものだけを残す（internal.h のように
// 同じ名前のヘッダーがツリーに何十もあるため）。
func (e *Engine) includersOf(ctx context.Context, rel string) ([]string, error) {
	// ツリー全体の #include を 1 回で読んだ表から引く（ヘッダーごとに全体を検索しない）。
	// 表づくりはツリー全体を読むので、問い合わせの ctx で止められるようにする
	by, err := search.IncludersIndex(ctx, e.Root)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		var out []string
		for _, from := range by[search.FileKey(rel)] {
			if !search.IsExcluded(e.Abs(from)) && !search.SamePath(from, rel) {
				out = append(out, from)
			}
		}
		return out, nil
	}
	nodes, err := search.GetIncludedBy(e.Abs(rel), e.Root, "")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range nodes {
		from := filepath.ToSlash(n.ID)
		if search.IsExcluded(e.Abs(from)) {
			continue
		}
		incs, _, err := e.includesOf(from)
		if err != nil {
			continue
		}
		for _, i := range incs {
			if search.SamePath(i, rel) {
				out = append(out, from)
				break
			}
		}
	}
	return out, nil
}

// ---- macro ----

// MacroValue はマクロ1つの値。
type MacroValue struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"` // 10 進。決まらなければ空
	Hex   string `json:"hex,omitempty"`
	Def   *Loc   `json:"def,omitempty"`
	Text  string `json:"text,omitempty"` // #define の行
	// Via は値を決めるのに使った途中のマクロとその値（検算のため）
	Via []string `json:"via,omitempty"`
	// 関数形式のマクロは呼ばれるまで値が無いので、値の代わりに定義（引数と本体）を返す
	Function bool     `json:"function,omitempty"`
	Params   []string `json:"params,omitempty"`
	Body     string   `json:"body,omitempty"` // 継続行をつないだ本体（コメントは落とす）
	// Profile はビルドの設定が値を与えた名前（この名前か途中の名前）と出どころ（NAME=V from X）
	Profile []string `json:"profile,omitempty"`
	Hint    string   `json:"hint,omitempty"`
}

// Macros は #define の値を整数まで計算する（別のマクロ、四則・ビット演算・シフト・
// 括弧・接尾辞を辿る）。関数形式のマクロ、定義が食い違うもの、整数にならないものは
// 値を空にして理由を添える。ビルドの設定が無ければ #if は評価しないので、条件で値が
// 分かれるマクロはどの定義を使ったかが分からない。設定があれば、設定が値を与える名前は
// その値を使い、設定で切れている #define は候補から外す。
func (e *Engine) Macros(ctx context.Context, names []string) ([]MacroValue, error) {
	if len(names) == 0 {
		return nil, errors.New("pass one or more macro names")
	}
	out := make([]MacroValue, 0, len(names))
	prof := e.ActiveProfile(ctx)
	for _, n := range names {
		mv := MacroValue{Name: n}
		if d, err := e.Definition(ctx, n, "", ""); err == nil {
			var defs []Loc
			var texts []string
			for _, h := range d.Hits {
				if h.Kind == "define" {
					defs = append(defs, Loc{File: h.File, Line: h.Line})
					texts = append(texts, h.Text)
				}
			}
			kept := len(defs)
			pick := 0
			if prof != nil && len(defs) > 1 {
				// 設定で切れている #define は数えない。1 つだけ残ればそれを見せる
				kept = 0
				for i, l := range defs {
					if !e.compiledOut(ctx, l.File, l.Line) {
						if kept == 0 {
							pick = i
						}
						kept++
					}
				}
			}
			if len(defs) > 0 {
				mv.Def = &defs[pick]
				mv.Text = texts[pick]
			}
			switch {
			case len(defs) > 1 && kept == 1:
				mv.Hint = strconv.Itoa(len(defs)) + " #defines; the profile compiles out all but this one"
			case kept > 1:
				mv.Hint = strconv.Itoa(len(defs)) + " #defines; they may sit under different #if branches (check with ifdef, or pass --define/--config so the profile decides)"
			}
		}
		switch st, _, from := prof.Lookup(n); st {
		case -1:
			mv.Hint = "the profile leaves " + n + " undefined (" + from + ")"
			out = append(out, mv)
			continue
		case 1:
			// 値は設定から。ツリーの #define は使っていないので示さない
			mv.Def, mv.Text, mv.Hint = nil, "", ""
		}
		// 名前ごとに計算する。途中で解決した名前がその名前の検算になる
		values := search.EvalMacroValuesProfile(ctx, []string{n}, e.Root, "", prof)
		for k := range values {
			if st, v, from := prof.Lookup(k); st == 1 {
				mv.Profile = append(mv.Profile, k+"="+v+" from "+from)
			}
		}
		sort.Strings(mv.Profile)
		if v, ok := values[n]; ok {
			mv.Value = v
			if i, err := strconv.ParseInt(v, 10, 64); err == nil && i >= 0 {
				mv.Hex = "0x" + strconv.FormatInt(i, 16)
			}
			for k, kv := range values {
				if k != n {
					mv.Via = append(mv.Via, k+"="+kv)
				}
			}
			sort.Strings(mv.Via)
		} else if v, final, ok := e.valueByExpansion(ctx, mv.Def, n); ok {
			mv.Value = strconv.FormatInt(v, 10)
			if v >= 0 {
				mv.Hex = "0x" + strconv.FormatInt(v, 16)
			}
			mv.Via = []string{"expands to " + final}
		} else if d, ok := e.functionMacro(mv.Def); ok {
			// 関数形式: 値が無いのは当然なので、足りない名前の手掛かりではなく定義を見せる
			mv.Function, mv.Params, mv.Body = true, d.Params, strings.TrimSpace(d.Body)
			if mv.Params == nil {
				mv.Params = []string{}
			}
		} else if mv.Hint == "" {
			switch {
			case mv.Def == nil:
				mv.Hint = "no #define found"
				if at := e.templateLine(ctx, n); at != "" {
					mv.Hint = "no #define in the tree; set by configure (" + at + "): pass --define " + n + "=VALUE or --config with the generated header"
				} else if !e.knownName(ctx, n) {
					mv.Hint = e.unknownNameHint(n, "macro", e.macroNames())
				}
			default:
				mv.Hint = "not a constant integer (a function-like macro, a string, or it uses something that is not a macro)"
				if missing := e.undefinedIn(ctx, *mv.Def); len(missing) > 0 {
					mv.Hint = "it uses " + strings.Join(missing, ", ") + ", which has no #define in the tree (a generated header such as config.h, or the build command, may define it)"
				}
			}
		}
		out = append(out, mv)
	}
	return out, nil
}

// valueByExpansion は object 形式のマクロ name（定義は def）を、関数形式のマクロや ## も
// 含めて展開してから計算する。値の連なりを辿る計算は object 形式のマクロだけを辿るので、
// BIT(1) や _IOR(...) で書いた定数はこちらで計算する。定義が複数あって選べないとき、
// 展開を上限で止めたときは計算しない。final は展開した式。
func (e *Engine) valueByExpansion(ctx context.Context, def *Loc, name string) (int64, string, bool) {
	if def == nil {
		return 0, "", false
	}
	if _, fn := e.functionMacro(def); fn {
		return 0, "", false
	}
	r, err := e.Expand(ctx, ExpandOptions{Expr: name})
	if err != nil || ctx.Err() != nil || r.Stopped != "" || r.Macros == 0 || len(r.Choices) > 0 {
		return 0, "", false // 途中で切れた展開は計算しない
	}
	v, ok := search.EvalConstExpr(r.Final, nil, search.CastTypes(e.Root))
	return v, r.Final, ok
}

// functionMacro は def の #define が関数形式ならその定義を返す。
func (e *Engine) functionMacro(def *Loc) (macroDef, bool) {
	if def == nil {
		return macroDef{}, false
	}
	d, ok := macroAt(e.Abs(def.File), def.Line)
	if !ok || !d.Func {
		return macroDef{}, false
	}
	return d, true
}

// undefinedIn はマクロの本体で使っている名前のうち、ツリーに #define も関数の定義も無い
// ものを返す（3 つまで）。値が決まらない理由を名指しするため。
func (e *Engine) undefinedIn(ctx context.Context, def Loc) []string {
	d, ok := macroAt(e.Abs(def.File), def.Line)
	if !ok {
		return nil
	}
	params := map[string]bool{}
	for _, p := range d.Params {
		params[p] = true
	}
	var out []string
	seen := map[string]bool{}
	prof := e.ActiveProfile(ctx)
	// 数（1UL、0x00000001、1e3、0b101）と文字・文字列（'a'）の中の英字は名前ではない
	body := reMacroLiteral.ReplaceAllString(d.Body, " ")
	for _, w := range reFlag.FindAllString(body, -1) {
		if params[w] || seen[w] || cKeyword[w] || cStandardName(w) || strings.HasPrefix(w, "__") {
			continue
		}
		if st, _, _ := prof.Lookup(w); st != 0 {
			continue // 設定が決めている名前は、値が決まらない理由ではない
		}
		seen[w] = true
		if len(e.indexDefs(ctx, w)) == 0 {
			out = append(out, w)
			if len(out) == 3 {
				break
			}
		}
	}
	return out
}

var reMacroLiteral = regexp.MustCompile(`'(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*"|\b\d[\w.]*`)

var cKeyword = map[string]bool{"sizeof": true, "int": true, "char": true, "long": true, "short": true, "unsigned": true,
	"signed": true, "void": true, "const": true, "struct": true, "union": true, "enum": true, "defined": true,
	"float": true, "double": true, "_Bool": true, "bool": true, "true": true, "false": true,
	"do": true, "while": true, "for": true, "if": true, "else": true, "switch": true, "case": true, "default": true,
	"break": true, "continue": true, "return": true, "goto": true, "typedef": true, "static": true, "extern": true,
	"volatile": true, "register": true, "inline": true, "restrict": true, "auto": true, "nullptr": true,
	"_Static_assert": true, "static_assert": true, "_Alignof": true, "alignof": true, "_Generic": true}

// cStandardNames は標準ヘッダーが定める名前。ツリーに #define が無いのが普通なので、
// 値が決まらない理由として挙げない（NULL を「ツリーに無い」と言うと読み手を迷わせる）。
var cStandardNames = map[string]bool{
	"NULL": true, "EOF": true, "errno": true, "stdin": true, "stdout": true, "stderr": true, "FILE": true,
	"offsetof": true, "assert": true, "va_list": true, "va_start": true, "va_arg": true, "va_end": true, "va_copy": true,
	"size_t": true, "ssize_t": true, "ptrdiff_t": true, "wchar_t": true, "intptr_t": true, "uintptr_t": true,
	"intmax_t": true, "uintmax_t": true, "off_t": true, "time_t": true,
	"CHAR_BIT": true, "CHAR_MAX": true, "CHAR_MIN": true, "SCHAR_MAX": true, "SCHAR_MIN": true, "UCHAR_MAX": true,
	"SHRT_MAX": true, "SHRT_MIN": true, "USHRT_MAX": true, "INT_MAX": true, "INT_MIN": true, "UINT_MAX": true,
	"LONG_MAX": true, "LONG_MIN": true, "ULONG_MAX": true, "LLONG_MAX": true, "LLONG_MIN": true, "ULLONG_MAX": true,
	"SIZE_MAX": true, "SSIZE_MAX": true, "PTRDIFF_MAX": true, "PTRDIFF_MIN": true, "INTPTR_MAX": true, "UINTPTR_MAX": true,
	"INTMAX_MAX": true, "UINTMAX_MAX": true, "EXIT_SUCCESS": true, "EXIT_FAILURE": true, "BUFSIZ": true, "PATH_MAX": true,
}

// reStdIntName は <stdint.h> の幅つきの型と限界（int32_t、UINT64_MAX、INT8_C など）。
var reStdIntName = regexp.MustCompile(`^(?:u?int(?:_least|_fast)?\d+_t|U?INT(?:_LEAST|_FAST)?\d+_(?:MAX|MIN|C))$`)

func cStandardName(w string) bool { return cStandardNames[w] || reStdIntName.MatchString(w) }
