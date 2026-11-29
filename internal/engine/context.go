package engine

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// context は「関数 X を理解するのに要るもの」を 1 回で返す。def・body・callees・callers・
// targets・members を別々に呼ぶと往復が増え、どれを呼ぶかの判断もエージェントに残る。
// 長い関数の本体は、頭と、呼び出しや return のある行の前後だけを残し、省いた所に
// 読み方（read FILE:a-b）を書く。

// ContextResult は1つの関数の読みどころ。
type ContextResult struct {
	Func    string        `json:"func"`
	Def     Def           `json:"def"`
	Defs    int           `json:"defs"` // 同じ名前の定義の数
	Cond    *Cond         `json:"cond,omitempty"`
	Body    []BodyChunk   `json:"body"`
	Lines   int           `json:"lines"` // 本体の行数
	Callees []Callee      `json:"callees"`
	Through []ContextHop  `json:"through,omitempty"` // 関数ポインタを通す呼び出しと、その行き先
	Callers []CallerNode  `json:"callers"`
	Types   []ContextType `json:"types,omitempty"`
	Hint    string        `json:"hint,omitempty"`
	// Truncated は呼び出し先・呼び出し元が全部ではないこと（上限で切った、または
	// 引けなかった）。理由は Hint に書く
	Truncated bool `json:"truncated,omitempty"`
	// Sections は呼び先・関数ポインタ・呼び元の取れ具合。空の一覧が「無い」のか
	// 「引けなかった・途中で切った」のかを、読む側が区別できるように
	Sections []ContextSection `json:"sections"`
}

// ContextSection は context の部分1つの取れ具合。
type ContextSection struct {
	Name   string `json:"name"`             // callees / through / callers
	State  string `json:"state"`            // ok / partial / failed
	Reason string `json:"reason,omitempty"` // partial と failed の理由
}

const (
	SectionOK      = "ok"
	SectionPartial = "partial"
	SectionFailed  = "failed"
)

// BodyChunk は本体のうち見せる部分（Elided は省いた行の範囲）。
type BodyChunk struct {
	Start  int    `json:"start_line"`
	End    int    `json:"end_line"`
	Text   string `json:"text,omitempty"`
	Elided bool   `json:"elided,omitempty"`
}

// ContextHop は関数ポインタを通す呼び出し1つと、その行き先の候補。
type ContextHop struct {
	Line    int      `json:"line"`
	Call    string   `json:"call"`
	Struct  string   `json:"struct,omitempty"`
	Targets []string `json:"targets,omitempty"`
}

// ContextType は引数に出てくる struct 1つ。
type ContextType struct {
	Name    string `json:"name"`
	Def     *Loc   `json:"def,omitempty"`
	Members int    `json:"members"`
	FuncPtr int    `json:"func_ptrs,omitempty"`
}

const (
	contextFullBody   = 80 // これより短い本体はそのまま
	contextHeadLines  = 20
	contextKeepLines  = 70
	contextMaxCallers = 15
	contextMaxCallees = 20
	contextMaxHops    = 6
)

// Context は word（または file と line）の関数の読みどころを集める。
func (e *Engine) Context(ctx context.Context, word, file string, line int) (ContextResult, error) {
	// 取り込みの閉包の印は、この問い合わせの中では 1 回だけ確かめる（visibility.go）
	ctx = withVisScope(ctx)
	res := ContextResult{Func: word, Body: []BodyChunk{}, Callees: []Callee{}, Callers: []CallerNode{}, Sections: []ContextSection{}}
	if file == "" || line < 1 {
		loc, err := e.ResolveFunc(ctx, word)
		if err != nil {
			return res, err
		}
		file, line = loc.File, loc.Line
	}
	b, err := e.FuncBody(ctx, BodyOptions{File: file, Line: line})
	if err != nil {
		return res, err
	}
	abs := e.Abs(b.File)
	lines, _ := search.CachedLines(abs)
	name := word
	for _, fr := range search.CachedFunctionRanges(abs) {
		if fr.Start <= line && line <= fr.End {
			name = fr.Name
		}
	}
	name, _ = splitQualified(name)
	res.Func = name
	// 定義の行は索引から（本体の範囲は前のコメントから始まることがある）
	defLine := b.Start
	if l, ok := e.linkageOf(ctx, name).find(b.File); ok && l.Line >= b.Start && l.Line <= b.End {
		defLine = l.Line
	} else if line >= b.Start && line <= b.End && word != "" {
		defLine = line
	}
	res.Def = Def{File: b.File, Line: defLine, Kind: "func"}
	if defLine >= 1 && defLine <= len(lines) {
		res.Def.Text = strings.TrimSpace(lines[defLine-1])
	}
	res.Def.Sig, res.Def.Doc = signatureAt(abs, defLine, "func")
	res.Defs = len(e.linkageOf(ctx, name).defs)
	if c := condAt(abs, b.Start); len(c) > 0 {
		res.Cond = &Cond{If: c}
	}
	res.Lines = b.End - b.Start + 1

	var wg sync.WaitGroup
	var callees CalleesResult
	var callers CallersResult
	var calleesErr, callersErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		// 名前を渡す: 自分の定義の行（シグネチャ）を呼び出し先として数えない
		callees, calleesErr = e.Callees(ctx, CalleesOptions{Word: name, File: b.File, Line: defLine})
	}()
	go func() {
		defer wg.Done()
		callers, callersErr = e.CallersWith(ctx, CallersOptions{Word: name + "@" + b.File, Depth: 1})
	}()
	wg.Wait()
	// キャンセルは中断として返す。空の呼び出し元を「呼ばれていない」と読ませない
	if err := ctx.Err(); err != nil {
		return res, err
	}
	// 本体は読めているので返す。引けなかった・切った部分は sections に書く（理由もそこに
	// ある。hint に同じことを繰り返さない）
	res.Sections = contextSections(name, callees, calleesErr, callers, callersErr)
	for _, sec := range res.Sections {
		if sec.State != SectionOK {
			res.Truncated = true
		}
	}

	for _, c := range callees.Callees {
		if c.Follow && len(res.Callees) < contextMaxCallees {
			res.Callees = append(res.Callees, c)
		}
	}
	res.Callers = callers.Callers
	if len(res.Callers) > contextMaxCallers {
		res.Callers = res.Callers[:contextMaxCallers]
	}
	for i, ic := range callees.Indirect {
		if i == contextMaxHops {
			break
		}
		// 行き先は callees が targets と同じ決め方で引いたもの
		hop := ContextHop{Line: ic.CallLine, Call: ic.Text, Struct: ic.Struct}
		for j, x := range ic.Targets {
			if j == 4 {
				break
			}
			hop.Targets = append(hop.Targets, x)
		}
		if more := ic.Total - len(hop.Targets); more > 0 {
			hop.Targets = append(hop.Targets, "+"+strconv.Itoa(more)+" more")
		}
		res.Through = append(res.Through, hop)
	}

	// 見せる行: 短い本体は全部。長い本体は頭と、呼び出し・return・関数ポインタの行の前後
	keep := map[int]bool{}
	if res.Lines <= contextFullBody {
		for i := b.Start; i <= b.End; i++ {
			keep[i] = true
		}
	} else {
		// 先に頭・呼び出し・return・関数ポインタの行そのものと最後の行を、次にその前後の行を
		// 入れる。上限は前後の行から削る（行の順に削ると、長い関数の後ろの呼び出しが消える）
		in := func(n int) bool { return n >= b.Start && n <= b.End }
		var core []int
		for i := b.Start; i < b.Start+contextHeadLines && i <= b.End; i++ {
			core = append(core, i)
		}
		for _, c := range res.Callees {
			core = append(core, c.CallLine)
		}
		for _, h := range res.Through {
			core = append(core, h.Line)
		}
		reRet := regexp.MustCompile(`^\s*return\b`)
		for i := b.Start; i <= b.End && i <= len(lines); i++ {
			if reRet.MatchString(lines[i-1]) {
				core = append(core, i)
			}
		}
		core = append(core, b.End)
		for _, n := range core {
			if in(n) {
				keep[n] = true
			}
		}
		for _, n := range core {
			for _, m := range []int{n - 1, n + 1} {
				if in(m) && !keep[m] && len(keep) < contextKeepLines {
					keep[m] = true
				}
			}
		}
	}
	for i := b.Start; i <= b.End && i <= len(lines); {
		if keep[i] {
			j := i
			var t []string
			for j <= b.End && keep[j] {
				t = append(t, lines[j-1])
				j++
			}
			res.Body = append(res.Body, BodyChunk{Start: i, End: j - 1, Text: strings.Join(t, "\n")})
			i = j
			continue
		}
		j := i
		for j <= b.End && !keep[j] {
			j++
		}
		res.Body = append(res.Body, BodyChunk{Start: i, End: j - 1, Elided: true})
		i = j
	}

	// 引数の struct
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?:struct\s+)?([A-Za-z_]\w*)\s*\*+\s*[A-Za-z_]\w*\s*[,)]`).FindAllStringSubmatch(res.Def.Sig, -1) {
		t := m[1]
		if seen[t] || t == "void" || t == "char" || t == "const" {
			continue
		}
		seen[t] = true
		owner, members, ok := search.StructMembers(e.Root, t)
		if !ok {
			continue
		}
		ct := ContextType{Name: t, Members: len(members), Def: e.structDef(ctx, owner)}
		if owner != t {
			ct.Name = t + " (" + owner + ")"
		}
		for _, mb := range members {
			if reFuncPtrType.MatchString(mb.Type) {
				ct.FuncPtr++
			}
		}
		res.Types = append(res.Types, ct)
	}
	return res, nil
}

// contextSections は呼び先・関数ポインタ・呼び元の取れ具合を決める。引けなかった部分を
// 空の一覧（無い）に見せず、切った部分を全部に見せない。
func contextSections(name string, callees CalleesResult, calleesErr error, callers CallersResult, callersErr error) []ContextSection {
	sec := func(n string, err error, why []string) ContextSection {
		switch {
		case err != nil:
			return ContextSection{Name: n, State: SectionFailed, Reason: err.Error()}
		case len(why) > 0:
			return ContextSection{Name: n, State: SectionPartial, Reason: strings.Join(why, "; ")}
		}
		return ContextSection{Name: n, State: SectionOK}
	}

	var ce []string
	if callees.Truncated {
		ce = append(ce, "the callee scan was cut short")
	}
	follow := 0
	for _, c := range callees.Callees {
		if c.Follow {
			follow++
		}
	}
	if follow > contextMaxCallees {
		ce = append(ce, "cut at "+strconv.Itoa(contextMaxCallees)+" of "+strconv.Itoa(follow)+"; `callees "+name+"` lists them all")
	}

	var th []string
	if callees.Truncated {
		th = append(th, "the callee scan was cut short")
	}
	if n := len(callees.Indirect); n > contextMaxHops {
		th = append(th, "cut at "+strconv.Itoa(contextMaxHops)+" of "+strconv.Itoa(n)+"; `callees "+name+"` lists them all")
	}

	var cr []string
	if callers.Truncated {
		cr = append(cr, "the caller search was cut short")
	}
	if callers.Fanout {
		cr = append(cr, "too many callers to follow")
	}
	if callers.MacroCut {
		cr = append(cr, "callers through wrapper macros were not all checked in time")
	}
	if callers.Unsure > 0 {
		cr = append(cr, strconv.Itoa(callers.Unsure)+" call(s) through a table member with an untraceable receiver were not counted")
	}
	if n := len(callers.Callers); n > contextMaxCallers {
		cr = append(cr, "cut at "+strconv.Itoa(contextMaxCallers)+" of "+strconv.Itoa(n)+"; `callers "+name+"` lists them all")
	}
	return []ContextSection{
		sec("callees", calleesErr, ce),
		sec("through", calleesErr, th),
		sec("callers", callersErr, cr),
	}
}
