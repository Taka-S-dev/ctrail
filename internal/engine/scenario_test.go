package engine

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 場面ごとの小さなツリー（testdata/scenarios/<場面>/）に、期待する答えをコメントで書き、
// 索引を作って確かめる。C の書き方ごとに「解けるか」を固定し、改善がどの場面に効いたかを
// 数えられるようにする。
//
// 書き方（どのファイルのどの行に書いてもよい）:
//
//	// want callers NAME = A B        直接の呼び出し元（関数・表の名前）の集合
//	// want callees NAME = A B        直接の呼び出し先（既定の絞り込みの後）の集合
//	// want indirect NAME = m n       関数ポインタ経由の呼び出しのメンバー名の集合
//	// want targets MEMBER TYPE = f g 関数ポインタのメンバーに入りうる関数の集合
//	// want typeof F:L EXPR = owner    その行の式の struct（struct でなく関数ポインタなら fp:型の名前）
//	// want targets-def NAME [TYPE] = f@file  行き先と、その定義のファイル（ルート相対、/ 区切り）
//	// want path FROM TO = a>b>c      経路（見つからないなら = none）
//	// want path-all FROM TO K = a>b>c a>d>c  --all で返る経路の集合（K 本まで）
//	// want impact NAME = A B         影響の届く関数（全段）の集合
//	// want def NAME = file           一番目の定義のファイル
//	// want def-kind NAME = kind@file:line  一番目の定義の種類と行
//	// want def-in NAME DIR = file    DIR の中に絞ったときの、一番目の定義のファイル
//	// want def-at NAME F:L = kind@f:l  その行で見えている定義（引数・ローカルが勝つ）
//	// want path-conf FROM TO = medium 経路の確かさ（一番弱い段）
//	// want path-bounds FROM TO = m     経路が無いとき、直接の呼び出しが途切れた関数ポインタのメンバー
//	// want path-stops FROM TO = outside:f:2 callback:g:cb  経路が無いとき、先へ進めなかった呼び出し
//	//                                  （種類:名前[:渡した関数][:2 件以上なら数]）
//	// want refs-type NAME TYPE = f g  そのstruct のメンバーとして NAME に書き込む関数の集合
//	// want refs-type-any NAME TYPE = f g  そのstruct のメンバーとして NAME を使う（読み書き問わず）関数の集合
//	// want refs-maywrite NAME TYPE = f g  --assign で「書くかもしれない」組に出る関数の集合
//	// want refs-via NAME TYPE = f:WRITE_ONCE  --assign で呼び出しを通して書き込む関数と、呼んでいる名前
//	// want refs-group-value NAME TYPE = v w  --assign --group value の見出し（値）の集合
//	// want refs-maybe NAME TYPE = file:line  --type で型を辿れずに「たぶん」に出る行の集合
//	// want refs-empty NAME TYPE|recv:EXPR = hint  --assign を --type か --receiver で絞って何も残らないときの hint
//	// want impact-untyped NAME TYPE = file:line  impact --type で型を辿れずに辿らなかった行の集合
//	// want unused DIR|FILE = f g      使われていない static 関数の集合
//	// want unused-out DIR|FILE = f g  使われていない static 関数のうち、コンパイルされないと分かるもの
//	// want unused-global DIR = f g     --global で使われていない外部リンケージの関数の集合
//	// want unused-global-maybe DIR = f:理由の頭の語 g:...  --global で「たぶん」になる関数
//	// want callers-arg NAME N = v w   呼び出しが N 番目の引数に渡している式の集合
//	// want callers2 NAME = T>A B       呼び出し元と、その下に付く行（表を通して呼ぶ所など）
//	// want callers-param NAME = A>F:L:relay  呼び出し元の下に付く、引数を呼ぶ行（重ねて出れば
//	//                                  その数だけ並ぶ。relay は渡し直した関数、無ければ -）
//	// want callers-kind NAME [DEPTH] = A:call B:ptr -:reg  呼び出し元（全段。関数の外は -）と行の種類
//	//                                  （call / ptr / reg / table / through / define / teardown / grammar /
//	//                                  pasted: マクロが ## で名前を作る行）
//	// want callers-likely NAME = A:off B:-+configure C:-+gap  呼び出し元と、#if の見込み
//	//                                  （無ければ -）。configure の雛形にある名前なら +configure、
//	//                                  Kconfig が欠けたツリーで見つからない CONFIG_X なら +gap
//	// want callers-cond NAME = A:X B   呼び出し元と、呼び出しの行を囲む #if（&& でつなぐ。
//	//                                  どこでも設定されないフラグには末尾に *）
//	// want enum NAME = A=0 B=?        enum のメンバーと値の集合（決まらない値は ?）
//	// want value N [PREFIX] = A B     値が N の enum のメンバーと #define の集合
//	// want value-bits N [PREFIX] = A B mask:M rest:0x4  --bits で値を組み立てる 1 ビットの定数、
//	//                                  収まる 2 ビット以上の定数（mask:）、埋まらないビット（rest:）
//	// want refs-global NAME = f g      --global --assign で残る、変数として書き込む関数の集合
//	// want refs-as NAME = f:member g:var  行ごとの使い方（メンバーと変数の名前が重なるとき）
//	// want refs-group-total NAME TYPE = n  --type --assign --group func で数えた件数
//	// want refs-read NAME [TYPE] = f:read,write  --read で残る関数と、行の使われ方
//	// want members TYPE = a b[16] c:3 f:fp d:COND u{i,c[6]}  書かれた順のメンバー（並びも比べる。
//	//                                  条件の空白は -、&& でつなぐ）
//	// want layout TYPE ABI = size:N a@0 b@4.3 c@-  配置の見積もり（止めたら stopped:MEMBER、
//	//                                  位置の無いメンバーは ?、数えないメンバーは -）
//	// want refs-read-global NAME = f:read   --read --global で残る関数と、行の使われ方
//	// want refs-read-group NAME TYPE = n    --type --read --group func で数えた件数
//	// want refs-total NAME LIMIT [assign] = shown/total  打ち切った一覧の件数（total は分からなければ 0）
//	// want refs-engine NAME DIR = engine:n  --dir で絞った参照の、答えた側と件数
//	// want impact-how NAME = f:how      3 段目までの関数と、Via との関係（空白は -）
//	// want impact-regs NAME = a b      辿っていない関数ポインタへの登録の名前の集合
//	// want impact-tables NAME = t:m:members=2:other=1:nocalls=s.m  関数の入った表ごとの、入っているメンバーと
//	//                                  辿らなかった使用（別のメンバー・名前だけ）、呼ぶ所の無いメンバー
//	// want includers FILE DEPTH = a b  取り込んでいるファイル（全段）の集合
//	// want includers-sources FILE DEPTH = a.c  --sources で残る翻訳単位（DEPTH 0 は辿り切る）
//	// want includers-more FILE DEPTH = n  段の上限で止めたとき、次の段で新しく見つかる数
//	// want indirect-to NAME = m>f m>g  callees が関数ポインタの呼び出しごとに引いた行き先
//	//                                  （引けなければ m>none）
//	// want callee-lines NAME = f:12    呼び出し先と、呼んでいる行
//	// want callee-conf NAME = f:high g:low  呼び出し先と、その定義の確かさ
//	// want callee-from NAME = cb:x_y   ローカルの関数ポインタに入れている値の出どころ（空白は _）
//	// want context-callees NAME = f g  context が並べる呼び出し先
//	// want targets-at FILE:LINE = f g  その行の関数ポインタの呼び出しの行き先
//	// want cycles SCOPE = f g+h        再帰の集合（1 つの循環の関数を + でつなぐ）
//	// want cycles-inc SCOPE = a.h+b.h  #include の循環の集合
//	// want hubs-callers SCOPE N = f:3  呼び出し元の数の上位 N 件（名前:数）
//	// want hub-headers SCOPE N = a.h:2:3  取り込む翻訳単位の数の上位 N 件（名前:直接:全部）
//	// want locks-exits NAME = 12:&l(spin)  ロックを持ったまま抜ける行と、そのロック（空白は落とす）
//	// want locks-calls NAME = 12:f:sk(sock)  ロックを持って呼んでいる行と名前と、そのロック
//	// want callers-held NAME = f:sk(sock)  呼び出し元と、呼び出しの行で持っているロック（無ければ f:-）
//	// want callers-held-outer NAME = f:l(spin)(byg)  --depth 2 で、上の段の呼び出し元から運んだロック
//	//                                  （空白は落とす。無ければ f:-）
//	// want locks-unheld NAME = 12      取っていないロックを放している行
//	// want refs-held NAME = f:l(spin) g:-  --assign --held で、書き込みの行で持っているロック（空白は落とす）
//	// want callers-asserts NAME = l(asserted)at12  callers --held で、NAME が持っていると言い切るロック（空白は落とす）
//	// want callers-value NAME N V = f:12  --arg N --value V で残る呼び出し（関数:行）
//	// want expand EXPR = TEXT          マクロを展開した式（EXPR に " = " は書けない）
//	// want expand-at FILE:LINE = TEXT  その行の文を展開したもの
//	// want expand-depth N -- EXPR = TEXT  N 段までだけ展開したもの
//	// want expand-keep A,B -- EXPR = TEXT  A と B を展開しないで残したもの
//	// want expand-alts EXPR = M:f:l    定義が複数あったマクロと、使った定義の集合
//	// want sig-decls F = f:l           impact --signature の宣言
//	// want sig-calls F = f:l:n         呼び出しと、渡している引数の数
//	// want sig-stores F = f:l:how      F を入れる所と使い方
//	// want sig-pointers F = *m t       同じ型の関数ポインタ（* は F を入れている先）
//	// want sig-macros F = M            F を呼ぶ・置き換えるマクロ
//	// want sig-through F = f:l:n       F を入れた表のメンバーを通す呼び出しと、渡している引数の数
//	// want targets-when NAME [TYPE] = f:if_x;else  行き先と、入れている行の実行の条件と #if
//	//                                  （条件は ; でつなぎ、空白は _。#if は #X で足す）
//	// want refs-recv NAME EXPR [read|assign] = f g  受け手の式が EXPR に合う、メンバーの使用（読み出し・書き込み）のある関数の集合
//	// want hooks SCOPE = v:c=1:s=1:v=0:u=1  関数ポインタの変数と、呼ぶ・入れる・前の値を取る・ほかの使用の数
//	// want hooks-sets SCOPE = v=f:if_x v>prev  入れる値と条件、前の値を受け取る変数
//	// want hooks-decls SCOPE = v:a.h:3  extern の宣言
//	// want hooks-unused SCOPE = v       宣言だけの変数
//	// want states-via VAR = A>B:via  遷移（元>先。元が決まらなければ空）と、呼び出しを通した書き込みの名前（無ければ -）
//	// want states-when VAR = A>B:if_x  遷移（元>先）と、代入の行の実行の条件（遷移元を決めたものは除く）
//	// want raises NAME DEPTH = ERROR:f>g  エラーを出す所の重さ（空白は _）と、起点からの関数の並び
//	// want raises-when NAME = elog:if_x  エラーを出す呼び出しと、その実行の条件（無ければ -）
//	// want raises-level NAME LEVEL = ERROR:f  重さを絞ったときの raises
//	// want exits-labels NAME = out:2>next  ラベルと、そこへの goto の数、落ちて続く先（無ければ -）
//	// want exits-when NAME = 12:if_err    抜ける所の行と、その実行の条件（無ければ -）
//	// want exits-leaks NAME = 30:malloc:p  確保の後に解放を通らずに抜ける行、確保の呼び出し、その変数
//
//	// want callers-built NAME P... = A B  ビルドの設定 P で only-built にした呼び出し元の集合
//	// want callers-profile NAME P... = A:no B:unknown C:-  呼び出し元と、設定での答え（#if の外は -）
//	// want callees-built NAME P... = f g    only-built にした呼び出し先の集合
//	// want refs-built NAME P... = f g       only-built にした参照の関数の集合
//	// want impact-built NAME P... = f g     only-built にした影響の届く関数の集合
//	// want path-built FROM TO P... = a>b    設定で切れている呼び出しを使わない経路
//	// want ifdef-profile F:L P... = unknown:X  行の答え（active / inactive / unknown）と決め手の名前
//	// want raises-profile NAME P... = call:line:yes  失敗の所と、設定での答え（#if の外は -）
//	// want expand-profile P... -- EXPR = text  設定 P で #define を選んで展開した結果
//	                                       （P は cfg:FILE、-DNAME[:V]、-UNAME を並べたもの。値は : で書く）
//	// want macro-profile P... -- NAME = v    設定 P での macro の値（決まらなければ ?）
//	// want enum-profile P... -- NAME = A=0 B=?  設定 P での enum のメンバーと値の集合
//	// want value-profile P... -- N [PREFIX] = A B  設定 P で値が N の定数の集合
//
// NAME は `name@file` で、同じ名前のうちそのファイルの定義を指せる。
// `want` の代わりに `todo` と書くと、まだ解けない場面として記録する（落ちても失敗に
// しない。解けたら知らせるので want に上げる）。

var reWant = regexp.MustCompile(`//\s*(want|todo)\s+([\w-]+)\s+(.+?)\s*=\s*(.*?)\s*$`)

type scenarioCase struct {
	kind   string // want / todo
	query  string
	args   []string
	expect string
	at     string
}

func TestScenarios(t *testing.T) {
	if !search.GtagsInPath() {
		t.Skip("gtags is not installed")
	}
	if _, _, ok := findCtagsBin(); !ok {
		t.Skip("ctags is not installed")
	}
	dirs, err := os.ReadDir(filepath.Join("testdata", "scenarios"))
	if err != nil {
		t.Fatal(err)
	}
	solved, total, todoSolved, todos := 0, 0, 0, 0
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		name := d.Name()
		t.Run(name, func(t *testing.T) {
			e, cases := scenarioTree(t, filepath.Join("testdata", "scenarios", name))
			for _, c := range cases {
				got, err := runScenarioCase(e, c)
				ok := err == nil && got == c.expect
				if c.kind == "todo" {
					todos++
					if ok {
						todoSolved++
						t.Logf("%s: todo now passes, promote it to want: %s %v = %s", c.at, c.query, c.args, got)
					}
					continue
				}
				total++
				if ok {
					solved++
					continue
				}
				if err != nil {
					t.Errorf("%s: %s %v: %v", c.at, c.query, c.args, err)
				} else {
					t.Errorf("%s: %s %v\n  got  %s\n  want %s", c.at, c.query, c.args, got, c.expect)
				}
			}
		})
	}
	t.Logf("scenarios: %d/%d want passed; %d/%d todo already pass", solved, total, todoSolved, todos)
}

// scenarioTree は場面のファイルを一時フォルダに写して索引を作り、期待の一覧を返す。
func scenarioTree(t *testing.T, src string) (*Engine, []scenarioCase) {
	t.Helper()
	root := t.TempDir()
	var cases []scenarioCase
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		dst := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for ln := 1; sc.Scan(); ln++ {
			m := reWant.FindStringSubmatch(sc.Text())
			if m == nil {
				continue
			}
			cases = append(cases, scenarioCase{
				kind: m[1], query: m[2], args: strings.Fields(m[3]), expect: normalizeExpect(m[2], m[4]),
				at: filepath.ToSlash(rel) + ":" + strconv.Itoa(ln),
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	r := e.Index(context.Background(), IndexOptions{Gtags: true, Ctags: true}, nil)
	for _, s := range r.Steps {
		if !s.OK {
			t.Fatalf("%s index failed: %s", s.Index, s.Message)
		}
	}
	return e, cases
}

// normalizeExpect は集合の期待を並べ替えて比べられる形にする。
func normalizeExpect(query, s string) string {
	switch query {
	case "path", "def", "path-conf", "def-at", "members", "layout", "expand", "expand-at", "path-built", "ifdef-profile", "expand-profile", "macro-profile", "expand-depth", "expand-keep", "refs-empty":
		return strings.TrimSpace(s)
	}
	return setString(strings.Fields(s))
}

func setString(xs []string) string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// splitAt は `name@file` を名前とファイルに分ける。
func splitAt(s string) (string, string) {
	if i := strings.Index(s, "@"); i > 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

func runScenarioCase(e *Engine, c scenarioCase) (string, error) {
	ctx := context.Background()
	arg := func(i int) string {
		if i < len(c.args) {
			return c.args[i]
		}
		return ""
	}
	switch c.query {
	case "callers":
		r, err := e.Callers(ctx, arg(0), "", "", 1)
		if err != nil {
			return "", err
		}
		var names []string
		for _, n := range r.Callers {
			names = append(names, n.Func)
		}
		return setString(names), nil
	case "impact-type":
		r, err := e.Impact(ctx, ImpactOptions{Word: arg(0), Type: arg(1), Depth: 1})
		if err != nil {
			return "", err
		}
		return setString(impactNames(r)), nil
	case "refs-type", "refs-type-any":
		r, err := e.References(ctx, RefOptions{Word: arg(0), Type: arg(1), Assign: c.query == "refs-type"})
		if err != nil {
			return "", err
		}
		var fs []string
		for _, x := range r.Refs {
			fs = append(fs, x.Func)
		}
		return setString(fs), nil
	case "refs-maywrite", "refs-via", "refs-maybe":
		r, err := e.References(ctx, RefOptions{Word: arg(0), Type: arg(1), Assign: c.query != "refs-maybe"})
		if err != nil {
			return "", err
		}
		var rows []string
		switch c.query {
		case "refs-maywrite":
			for _, x := range r.MayWrite {
				rows = append(rows, x.Func)
			}
		case "refs-via":
			for _, x := range r.Refs {
				if x.Via != "" {
					rows = append(rows, x.Func+":"+x.Via)
				}
			}
		case "refs-maybe":
			for _, x := range r.Maybe {
				rows = append(rows, x.File+":"+strconv.Itoa(x.Line))
			}
		}
		return setString(rows), nil
	case "refs-empty":
		o := RefOptions{Word: arg(0), Assign: true}
		if r, ok := strings.CutPrefix(arg(1), "recv:"); ok {
			o.Receiver = r
		} else {
			o.Type = arg(1)
		}
		r, err := e.References(ctx, o)
		if err != nil {
			return "", err
		}
		return r.Hint, nil
	case "refs-group-value":
		r, err := e.GroupReferences(ctx, RefOptions{Word: arg(0), Type: arg(1), Assign: true, Group: "value"})
		if err != nil {
			return "", err
		}
		var keys []string
		for _, g := range r.Groups {
			keys = append(keys, g.Key)
		}
		return setString(keys), nil
	case "impact-untyped":
		r, err := e.Impact(ctx, ImpactOptions{Word: arg(0), Type: arg(1), Depth: 1})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, s := range r.UntypedAt {
			rows = append(rows, strings.Fields(s)[0])
		}
		return setString(rows), nil
	case "states-via":
		r, err := e.States(ctx, arg(0), "", "")
		if err != nil {
			return "", err
		}
		var rows []string
		for _, f := range r.Summary.From {
			for _, ed := range f.Edges {
				via := ed.Via
				if via == "" {
					via = "-"
				}
				rows = append(rows, f.From+">"+ed.To+":"+via)
			}
		}
		return setString(rows), nil
	case "refs-global", "refs-as":
		r, err := e.References(ctx, RefOptions{Word: arg(0), Global: c.query == "refs-global", Assign: c.query == "refs-global"})
		if err != nil {
			return "", err
		}
		var fs []string
		for _, x := range r.Refs {
			if c.query == "refs-as" {
				if x.Func != "" {
					fs = append(fs, x.Func+":"+x.As)
				}
				continue
			}
			fs = append(fs, x.Func)
		}
		return setString(fs), nil
	case "refs-read", "refs-read-global":
		r, err := e.References(ctx, RefOptions{Word: arg(0), Type: arg(1), Read: true, Global: c.query == "refs-read-global"})
		if err != nil {
			return "", err
		}
		var fs []string
		for _, x := range r.Refs {
			if x.Func != "" {
				fs = append(fs, x.Func+":"+x.Access)
			}
		}
		return setString(fs), nil
	case "members":
		r, err := e.MembersWith(ctx, MembersOptions{Type: arg(0)})
		if err != nil {
			return "", err
		}
		return strings.Join(scenarioFields(r.Fields), " "), nil
	case "layout":
		r, err := e.MembersWith(ctx, MembersOptions{Type: arg(0), Layout: true, ABI: arg(1)})
		if err != nil {
			return "", err
		}
		if r.Layout == nil {
			return "no layout", nil
		}
		head := "size:" + strconv.FormatInt(r.Layout.Size, 10)
		if r.Layout.Stopped != "" {
			head = "stopped:" + strings.SplitN(r.Layout.Stopped, ":", 2)[0]
		}
		out := []string{head}
		for _, f := range r.Fields {
			at := "?"
			switch {
			case f.NotCounted:
				at = "-"
			case f.Offset != nil:
				at = strconv.FormatInt(*f.Offset, 10)
				if f.Bit != nil {
					at += "." + strconv.FormatInt(*f.Bit, 10)
				}
			case f.RelOffset != nil:
				at = f.After + "+" + strconv.FormatInt(*f.RelOffset, 10)
			}
			out = append(out, f.Name+"@"+at)
		}
		return strings.Join(out, " "), nil
	case "refs-read-group":
		r, err := e.GroupReferences(ctx, RefOptions{Word: arg(0), Type: arg(1), Read: true, Group: "func"})
		if err != nil {
			return "", err
		}
		return strconv.Itoa(r.Total), nil
	case "refs-group-total":
		r, err := e.GroupReferences(ctx, RefOptions{Word: arg(0), Type: arg(1), Assign: true, Group: "func"})
		if err != nil {
			return "", err
		}
		return strconv.Itoa(r.Total), nil
	case "refs-total":
		n, _ := strconv.Atoi(arg(1))
		r, err := e.References(ctx, RefOptions{Word: arg(0), Limit: n, Assign: arg(2) == "assign"})
		if err != nil {
			return "", err
		}
		return strconv.Itoa(len(r.Refs)) + "/" + strconv.Itoa(r.Total), nil
	case "refs-engine":
		r, err := e.References(ctx, RefOptions{Word: arg(0), Dir: arg(1)})
		if err != nil {
			return "", err
		}
		return r.Engine + ":" + strconv.Itoa(len(r.Refs)), nil
	case "impact-how":
		r, err := e.Impact(ctx, ImpactOptions{Word: arg(0), Depth: 3})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, lv := range r.Levels {
			for _, f := range lv.Funcs {
				how := f.How
				switch {
				case f.Table:
					how = "table"
				case how == "":
					how = "calls"
				}
				rows = append(rows, f.Func+":"+strings.ReplaceAll(how, " ", "-"))
			}
		}
		return setString(rows), nil
	case "impact-tables":
		r, err := e.Impact(ctx, ImpactOptions{Word: arg(0), Depth: 3})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, n := range r.TableNotes {
			row := n.Table + ":"
			for i, m := range n.Members {
				if i > 0 {
					row += ","
				}
				row += m[strings.LastIndex(m, ".")+1:]
			}
			if n.OtherMembers > 0 {
				row += ":members=" + strconv.Itoa(n.OtherMembers)
			}
			if n.Other > 0 {
				row += ":other=" + strconv.Itoa(n.Other)
			}
			if len(n.NoCalls) > 0 {
				row += ":nocalls=" + strings.Join(n.NoCalls, ",")
			}
			rows = append(rows, row)
		}
		return setString(rows), nil
	case "impact-regs":
		r, err := e.Impact(ctx, ImpactOptions{Word: arg(0), Depth: 3})
		if err != nil {
			return "", err
		}
		var names []string
		for _, g := range r.Registrations {
			names = append(names, g.Name)
		}
		return setString(names), nil
	case "includers", "includers-more", "includers-sources":
		n, _ := strconv.Atoi(arg(1))
		r, err := e.IncludersWith(ctx, IncludersOptions{File: arg(0), Depth: n, Sources: c.query == "includers-sources"})
		if err != nil {
			return "", err
		}
		if c.query == "includers-more" {
			return strconv.Itoa(r.More), nil
		}
		var files []string
		for _, lv := range r.Levels {
			files = append(files, lv.Files...)
		}
		return setString(files), nil
	case "unused", "unused-out":
		r, err := e.Unused(ctx, arg(0))
		if err != nil {
			return "", err
		}
		var names []string
		for _, f := range r.Funcs {
			if c.query == "unused" && f.Maybe == "" || c.query == "unused-out" && f.CompiledOut != "" {
				names = append(names, f.Func)
			}
		}
		return setString(names), nil
	case "unused-global", "unused-global-maybe":
		r, err := e.UnusedWith(ctx, arg(0), true)
		if err != nil {
			return "", err
		}
		var names []string
		for _, f := range r.Funcs {
			switch {
			case c.query == "unused-global" && f.Maybe == "":
				names = append(names, f.Func)
			case c.query == "unused-global-maybe" && f.Maybe != "":
				names = append(names, f.Func+":"+strings.Fields(f.Maybe)[0])
			}
		}
		return setString(names), nil
	case "callers-arg":
		n, _ := strconv.Atoi(arg(1))
		r, err := e.CallersWith(ctx, CallersOptions{Word: arg(0), Depth: 1, Arg: n})
		if err != nil {
			return "", err
		}
		var vals []string
		for _, a := range r.Args {
			vals = append(vals, strings.ReplaceAll(a.Value, " ", ""))
		}
		return setString(vals), nil
	case "callers-kind":
		depth, _ := strconv.Atoi(arg(1))
		r, err := e.Callers(ctx, arg(0), "", "", max(depth, 1))
		if err != nil {
			return "", err
		}
		var rows []string
		var walk func(ns []CallerNode)
		walk = func(ns []CallerNode) {
			for _, n := range ns {
				name, kind := n.Func, "call"
				if name == "" {
					name = "-"
				}
				switch {
				case n.Define != "":
					name, kind = n.Define, "define"
				case n.Pasted != "":
					kind = "pasted"
				case n.Grammar:
					kind = "grammar"
				case n.Teardown != "":
					kind = "teardown"
				case n.Table:
					kind = "table"
				case n.Through != "":
					kind = "through"
				case n.Func == "":
					kind = "reg"
				case n.Indirect:
					kind = "ptr"
				}
				rows = append(rows, name+":"+kind)
				walk(n.Callers)
			}
		}
		walk(r.Callers)
		return setString(rows), nil
	case "callers-exported":
		// 呼び出し元とは別に書き添える書き出しの行（マクロの名前）
		r, err := e.Callers(ctx, arg(0), "", "", 1)
		if err != nil {
			return "", err
		}
		var ms []string
		for _, x := range r.Exported {
			ms = append(ms, x.Macro)
		}
		return setString(ms), nil
	case "callers2":
		r, err := e.Callers(ctx, arg(0), "", "", 1)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, n := range r.Callers {
			if len(n.Callers) == 0 {
				rows = append(rows, n.Func)
			}
			for _, c := range n.Callers {
				rows = append(rows, n.Func+">"+c.Func)
			}
		}
		return setString(rows), nil
	case "callers-param":
		r, err := e.Callers(ctx, arg(0), "", "", 1)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, n := range r.Callers {
			for _, c := range n.Callers {
				if c.Param > 0 {
					rows = append(rows, n.Func+">"+c.Func+":"+strconv.Itoa(c.CallLine)+":"+orDash(c.Relay))
				}
			}
		}
		sort.Strings(rows) // 重ねて出た行も数える（集合にしない）
		return strings.Join(rows, " "), nil
	case "callers-likely":
		r, err := e.Callers(ctx, arg(0), "", "", 1)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, n := range r.Callers {
			l := "-"
			if n.Cond != nil {
				if n.Cond.Likely != "" {
					l = n.Cond.Likely
				}
				if len(n.Cond.Configured) > 0 {
					l += "+configure"
				}
				if len(n.Cond.ConfigGap) > 0 {
					l += "+gap"
				}
			}
			rows = append(rows, n.Func+":"+l)
		}
		return setString(rows), nil
	case "callers-cond":
		r, err := e.Callers(ctx, arg(0), "", "", 1)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, n := range r.Callers {
			row := n.Func
			if n.Cond != nil {
				unset := map[string]bool{}
				for _, u := range n.Cond.Unset {
					unset[u] = true
				}
				var parts []string
				for _, c := range n.Cond.If {
					p := strings.ReplaceAll(c, " ", "")
					for _, f := range condFlags([]string{c}) {
						if unset[f] {
							p += "*"
							break
						}
					}
					parts = append(parts, p)
				}
				row += ":" + strings.Join(parts, "&&")
			}
			rows = append(rows, row)
		}
		return setString(rows), nil
	case "callees", "indirect":
		w, file := splitAt(arg(0))
		o := CalleesOptions{Word: w}
		if file != "" {
			d, err := e.Definition(ctx, w, file, "")
			if err != nil || len(d.Hits) == 0 {
				return "", err
			}
			for _, h := range d.Hits {
				if h.File == file && h.Kind == "func" {
					o.File, o.Line = h.File, h.Line
				}
			}
		}
		r, err := e.Callees(ctx, o)
		if err != nil {
			return "", err
		}
		var names []string
		if c.query == "callees" {
			for _, x := range r.Callees {
				names = append(names, x.Name)
			}
		} else {
			for _, x := range r.Indirect {
				names = append(names, x.Name)
			}
		}
		return setString(names), nil
	case "indirect-to", "callee-lines", "callee-from", "callee-conf":
		r, err := e.Callees(ctx, CalleesOptions{Word: arg(0)})
		if err != nil {
			return "", err
		}
		var rows []string
		switch c.query {
		case "indirect-to":
			for _, x := range r.Indirect {
				if !x.Resolved || len(x.Targets) == 0 {
					rows = append(rows, x.Name+">none")
				}
				for _, t := range x.Targets {
					rows = append(rows, x.Name+">"+t)
				}
			}
		case "callee-lines":
			for _, x := range r.Callees {
				rows = append(rows, x.Name+":"+strconv.Itoa(x.CallLine))
			}
		case "callee-conf":
			for _, x := range r.Callees {
				rows = append(rows, x.Name+":"+x.Confidence)
			}
		default:
			for _, x := range r.Callees {
				for _, f := range x.From {
					rows = append(rows, x.Name+":"+strings.ReplaceAll(f, " ", "_"))
				}
			}
		}
		return setString(rows), nil
	case "context-callees":
		r, err := e.Context(ctx, arg(0), "", 0)
		if err != nil {
			return "", err
		}
		var names []string
		for _, x := range r.Callees {
			names = append(names, x.Name)
		}
		return setString(names), nil
	case "targets-at":
		f, l, _ := strings.Cut(arg(0), ":")
		n, _ := strconv.Atoi(l)
		r, err := e.Targets(ctx, TargetsOptions{File: f, Line: n})
		if err != nil {
			return "", err
		}
		var names []string
		for _, x := range r.Targets {
			names = append(names, x.Func)
		}
		return setString(names), nil
	case "targets":
		r, err := e.Targets(ctx, TargetsOptions{Member: arg(0), Struct: arg(1)})
		if err != nil {
			return "", err
		}
		var names []string
		for _, x := range r.Targets {
			names = append(names, x.Func)
		}
		return setString(names), nil
	case "typeof":
		file, line, ok := strings.Cut(arg(0), ":")
		if !ok {
			return "", errors.New("want F:L")
		}
		n, err := strconv.Atoi(line)
		if err != nil {
			return "", err
		}
		r, err := e.TypeOf(ctx, file, n, arg(1))
		if err != nil {
			return "", err
		}
		if r.Struct == "" {
			if r.FuncPtr {
				return "fp:" + r.Type, nil
			}
			return "none", nil
		}
		return r.Struct, nil
	case "targets-def":
		r, err := e.Targets(ctx, TargetsOptions{Member: arg(0), Struct: arg(1)})
		if err != nil {
			return "", err
		}
		var names []string
		for _, x := range append(r.Targets, r.Untyped...) {
			f := "-"
			if x.Def != nil {
				f = x.Def.File
			}
			names = append(names, x.Func+"@"+f)
		}
		return setString(names), nil
	case "refs-recv":
		r, err := e.References(ctx, RefOptions{Word: arg(0), Receiver: arg(1), Read: arg(2) == "read", Assign: arg(2) == "assign"})
		if err != nil {
			return "", err
		}
		var fs []string
		for _, x := range r.Refs {
			fs = append(fs, x.Func)
		}
		return setString(fs), nil
	case "hooks", "hooks-unused", "hooks-sets", "hooks-decls":
		r, err := e.Hooks(ctx, arg(0))
		if err != nil {
			return "", err
		}
		var rows []string
		switch c.query {
		case "hooks-unused":
			rows = r.Unused
		case "hooks":
			for _, h := range r.Hooks {
				rows = append(rows, h.Name+":c="+strconv.Itoa(h.NCalls)+":s="+strconv.Itoa(h.NSets)+":v="+strconv.Itoa(h.NSaves)+":u="+strconv.Itoa(h.Uses))
			}
		case "hooks-decls":
			for _, h := range r.Hooks {
				for _, d := range h.Decls {
					rows = append(rows, h.Name+":"+d.File+":"+strconv.Itoa(d.Line))
				}
			}
		default:
			for _, h := range r.Hooks {
				for _, s := range h.Sets {
					g := append([]string(nil), s.When...)
					if s.Cond != nil {
						for _, x := range s.Cond.If {
							g = append(g, "#"+x)
						}
					}
					rows = append(rows, h.Name+"="+s.Value+":"+strings.ReplaceAll(strings.Join(g, ";"), " ", "_"))
				}
				for _, s := range h.Saves {
					rows = append(rows, h.Name+">"+s.Value)
				}
			}
		}
		return setString(rows), nil
	case "states-when":
		r, err := e.States(ctx, arg(0), "", "")
		if err != nil {
			return "", err
		}
		var rows []string
		for _, f := range r.Summary.From {
			for _, ed := range f.Edges {
				rows = append(rows, f.From+">"+ed.To+":"+strings.ReplaceAll(strings.Join(ed.When, ";"), " ", "_"))
			}
		}
		return setString(rows), nil
	case "targets-when":
		r, err := e.Targets(ctx, TargetsOptions{Member: arg(0), Struct: arg(1)})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, x := range append(r.Targets, r.Untyped...) {
			for _, a := range x.At {
				g := append([]string(nil), a.When...)
				if a.Cond != nil {
					for _, c := range a.Cond.If {
						g = append(g, "#"+c)
					}
				}
				rows = append(rows, x.Func+":"+strings.ReplaceAll(strings.Join(g, ";"), " ", "_"))
			}
		}
		return setString(rows), nil
	case "callers-built", "callers-profile", "callees-built", "refs-built", "impact-built", "path-built", "ifdef-profile", "raises-profile":
		return runProfileCase(e, c)
	case "path":
		r, err := e.Path(ctx, arg(0), arg(1), 0, "")
		if err != nil {
			return "", err
		}
		if !r.Found {
			return "none", nil
		}
		var chain []string
		for _, s := range r.Path {
			chain = append(chain, s.Func)
		}
		return strings.Join(chain, ">"), nil
	case "path-all":
		k, _ := strconv.Atoi(arg(2))
		r, err := e.PathAll(ctx, arg(0), arg(1), 0, "", k)
		if err != nil {
			return "", err
		}
		var got []string
		for _, p := range r.Paths {
			if p.Found {
				got = append(got, pathKey(p))
			}
		}
		if len(got) == 0 {
			return "none", nil
		}
		return setString(got), nil
	case "path-bounds":
		r, err := e.Path(ctx, arg(0), arg(1), 0, "")
		if err != nil {
			return "", err
		}
		var ms []string
		for _, b := range r.Boundaries {
			ms = append(ms, b.Member)
		}
		return setString(ms), nil
	case "path-stops":
		r, err := e.Path(ctx, arg(0), arg(1), 0, "")
		if err != nil {
			return "", err
		}
		var ss []string
		for _, st := range r.Stops {
			s := st.Kind + ":" + st.Name
			if st.Passed != "" {
				s += ":" + st.Passed
			}
			if st.Count > 1 {
				s += ":" + strconv.Itoa(st.Count)
			}
			ss = append(ss, s)
		}
		return setString(ss), nil
	case "path-conf":
		r, err := e.Path(ctx, arg(0), arg(1), 0, "")
		if err != nil {
			return "", err
		}
		if !r.Found {
			return "none", nil
		}
		return r.Confidence, nil
	case "impact":
		r, err := e.Impact(ctx, ImpactOptions{Word: arg(0), Depth: 3})
		if err != nil {
			return "", err
		}
		return setString(impactNames(r)), nil
	case "cycles", "cycles-inc":
		var r CyclesResult
		var err error
		if c.query == "cycles" {
			r, err = e.Cycles(ctx, arg(0))
		} else {
			r, err = e.IncludeCycles(ctx, arg(0))
		}
		if err != nil {
			return "", err
		}
		var cs []string
		for _, cy := range r.Cycles {
			var names []string
			for _, n := range cy.Nodes {
				names = append(names, n.Name)
			}
			sort.Strings(names)
			cs = append(cs, strings.Join(names, "+"))
		}
		return setString(cs), nil
	case "locks-exits", "locks-calls":
		r, err := e.Locks(ctx, arg(0), "", 0)
		if err != nil {
			return "", err
		}
		nospace := func(xs []string) string { return strings.ReplaceAll(strings.Join(xs, ","), " ", "") }
		var rows []string
		if c.query == "locks-exits" {
			for _, x := range r.Exits {
				rows = append(rows, strconv.Itoa(x.Line)+":"+nospace(x.Held))
			}
		} else {
			for _, x := range r.Calls {
				rows = append(rows, strconv.Itoa(x.Line)+":"+x.Func+":"+nospace(x.Held))
			}
		}
		return setString(rows), nil
	case "callers-value":
		n, _ := strconv.Atoi(arg(1))
		r, err := e.CallersWith(ctx, CallersOptions{Word: arg(0), Depth: 1, Arg: n, Value: arg(2)})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, x := range r.Callers {
			rows = append(rows, x.Func+":"+strconv.Itoa(x.CallLine))
			for _, m := range x.MoreCalls {
				rows = append(rows, x.Func+":"+strconv.Itoa(m.CallLine))
			}
		}
		return setString(rows), nil
	case "refs-held":
		r, err := e.References(ctx, RefOptions{Word: arg(0), Assign: true, Held: true})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, x := range r.Refs {
			h := strings.ReplaceAll(strings.Join(x.Held, ","), " ", "")
			if h == "" {
				h = "-"
			}
			rows = append(rows, x.Func+":"+h)
		}
		return setString(rows), nil
	case "callers-asserts":
		r, err := e.CallersWith(ctx, CallersOptions{Word: arg(0), Depth: 1, Held: true})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, a := range r.Asserts {
			rows = append(rows, strings.ReplaceAll(a, " ", ""))
		}
		return setString(rows), nil
	case "locks-unheld":
		r, err := e.Locks(ctx, arg(0), "", 0)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, u := range r.Unheld {
			rows = append(rows, strconv.Itoa(u.Line))
		}
		return setString(rows), nil
	case "callers-held-outer":
		r, err := e.CallersWith(ctx, CallersOptions{Word: arg(0), Depth: 2, Held: true})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, n := range r.Callers {
			h := strings.ReplaceAll(strings.Join(n.HeldOuter, ","), " ", "")
			if h == "" {
				h = "-"
			}
			rows = append(rows, n.Func+":"+h)
		}
		return setString(rows), nil
	case "callers-held":
		r, err := e.CallersWith(ctx, CallersOptions{Word: arg(0), Depth: 1, Held: true})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, n := range r.Callers {
			h := strings.ReplaceAll(strings.Join(n.Held, ","), " ", "")
			if h == "" {
				h = "-"
			}
			rows = append(rows, n.Func+":"+h)
		}
		return setString(rows), nil
	case "raises", "raises-when", "raises-level":
		o := RaisesOptions{}
		o.Word = arg(0)
		if c.query == "raises" {
			o.Depth, _ = strconv.Atoi(arg(1))
		}
		if c.query == "raises-level" {
			o.Level = []string{arg(1)}
		}
		r, err := e.Raises(ctx, o)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, g := range r.Groups {
			for _, s := range g.Sites {
				if c.query == "raises-when" {
					w := strings.Join(s.When, ";")
					if w == "" {
						w = "-"
					}
					rows = append(rows, strings.ReplaceAll(s.Call+":"+w, " ", "_"))
					continue
				}
				chain := []string{}
				for _, h := range s.Via {
					chain = append(chain, h.Func)
				}
				chain = append(chain, s.Func)
				rows = append(rows, strings.ReplaceAll(s.Level, " ", "_")+":"+strings.Join(chain, ">"))
			}
		}
		return setString(rows), nil
	case "exits-labels", "exits-when", "exits-leaks":
		r, err := e.Exits(ctx, ExitsOptions{Word: arg(0)})
		if err != nil {
			return "", err
		}
		var rows []string
		switch c.query {
		case "exits-labels":
			for _, l := range r.Labels {
				to := l.FallsTo
				if to == "" {
					to = "-"
				}
				rows = append(rows, l.Name+":"+strconv.Itoa(len(l.Gotos))+">"+to)
			}
		case "exits-when":
			for _, x := range r.Exits {
				w := strings.Join(x.When, ";")
				if w == "" {
					w = "-"
				}
				rows = append(rows, strings.ReplaceAll(strconv.Itoa(x.Line)+":"+w, " ", "_"))
			}
		default:
			for _, l := range r.Leaks {
				rows = append(rows, strconv.Itoa(l.Exit)+":"+l.Call+":"+l.Var)
			}
		}
		return setString(rows), nil
	case "hubs-callers":
		n, _ := strconv.Atoi(arg(1))
		r, err := e.Hubs(ctx, arg(0), n)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, h := range r.ByCallers {
			rows = append(rows, h.Func+":"+strconv.Itoa(h.Callers))
		}
		return setString(rows), nil
	case "hub-headers":
		n, _ := strconv.Atoi(arg(1))
		r, err := e.HeaderHubs(ctx, arg(0), n)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, h := range r.Headers {
			rows = append(rows, h.File+":"+strconv.Itoa(h.Direct)+":"+strconv.Itoa(h.Sources))
		}
		return setString(rows), nil
	case "def-at":
		f, l, _ := strings.Cut(arg(1), ":")
		n, _ := strconv.Atoi(l)
		r, err := e.DefinitionAt(ctx, arg(0), f, n)
		if err != nil {
			return "", err
		}
		if len(r.Hits) == 0 {
			return "none", nil
		}
		return r.Hits[0].Kind + "@" + r.Hits[0].File + ":" + strconv.Itoa(r.Hits[0].Line), nil
	case "enum":
		r, err := e.Enum(ctx, arg(0))
		if err != nil {
			return "", err
		}
		var rows []string
		for _, en := range r.Enums {
			for _, m := range en.Members {
				v := m.Value
				if v == "" {
					v = "?"
				}
				rows = append(rows, m.Name+"="+v)
			}
		}
		return setString(rows), nil
	case "value-bits":
		r, err := e.ValuesWith(ctx, ValueOptions{Value: arg(0), Prefix: arg(1), Bits: true})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, p := range r.Bits.Parts {
			rows = append(rows, p.Name)
		}
		for _, m := range r.Bits.Masks {
			rows = append(rows, "mask:"+m.Name)
		}
		if r.Bits.Remainder != "" {
			rows = append(rows, "rest:"+r.Bits.Remainder)
		}
		return setString(rows), nil
	case "value":
		r, err := e.Values(ctx, arg(0), arg(1), 0)
		if err != nil {
			return "", err
		}
		var names []string
		for _, h := range r.Hits {
			names = append(names, h.Name)
		}
		return setString(names), nil
	case "def-kind":
		r, err := e.Definition(ctx, arg(0), "", "")
		if err != nil {
			return "", err
		}
		if len(r.Hits) == 0 {
			return "none", nil
		}
		return r.Hits[0].Kind + "@" + r.Hits[0].File + ":" + strconv.Itoa(r.Hits[0].Line), nil
	case "def":
		r, err := e.Definition(ctx, arg(0), "", "")
		if err != nil {
			return "", err
		}
		if len(r.Hits) == 0 {
			return "none", nil
		}
		return r.Hits[0].File, nil
	case "sig-decls", "sig-calls", "sig-stores", "sig-pointers", "sig-macros", "sig-through":
		r, err := e.SignatureImpact(ctx, arg(0), "")
		if err != nil {
			return "", err
		}
		var xs []string
		pick := map[string][]SigSite{"sig-decls": r.Decls, "sig-calls": r.Calls,
			"sig-stores": r.Stores, "sig-pointers": r.Pointers, "sig-macros": r.Macros, "sig-through": r.Through}[c.query]
		for _, x := range pick {
			at := x.File + ":" + strconv.Itoa(x.Line)
			switch c.query {
			case "sig-calls", "sig-through":
				at += ":" + strconv.Itoa(x.Args)
			case "sig-stores":
				at += ":" + x.How
			case "sig-pointers":
				at = x.Name
				if x.Holds {
					at = "*" + at
				}
			case "sig-macros":
				at = x.Name
			}
			xs = append(xs, at)
		}
		return setString(xs), nil
	case "macro-profile", "enum-profile", "value-profile":
		// 引数は 設定 -- 名前（value は 値 [頭]）
		i := 0
		for i < len(c.args) && c.args[i] != "--" {
			i++
		}
		if i >= len(c.args)-1 {
			return "", errors.New("want PROFILE -- NAME")
		}
		pctx, err := e.WithProfile(ctx, scenarioProfile(c.args[:i], false))
		if err != nil {
			return "", err
		}
		rest := c.args[i+1:]
		var rows []string
		switch c.query {
		case "macro-profile":
			r, err := e.Macros(pctx, rest[:1])
			if err != nil {
				return "", err
			}
			v := r[0].Value
			if v == "" {
				v = "?"
			}
			return v, nil
		case "enum-profile":
			r, err := e.Enum(pctx, rest[0])
			if err != nil {
				return "", err
			}
			for _, en := range r.Enums {
				for _, m := range en.Members {
					v := m.Value
					if v == "" {
						v = "?"
					}
					rows = append(rows, m.Name+"="+v)
				}
			}
		default:
			prefix := ""
			if len(rest) > 1 {
				prefix = rest[1]
			}
			r, err := e.Values(pctx, rest[0], prefix, 0)
			if err != nil {
				return "", err
			}
			for _, h := range r.Hits {
				rows = append(rows, h.Name)
			}
		}
		return setString(rows), nil
	case "expand-profile":
		// 引数は 設定 -- 式（設定は cfg:FILE、-DNAME[=V]、-UNAME）
		i := 0
		for i < len(c.args) && c.args[i] != "--" {
			i++
		}
		if i == len(c.args) {
			return "", errors.New("want PROFILE -- EXPR")
		}
		pctx, err := e.WithProfile(ctx, scenarioProfile(c.args[:i], false))
		if err != nil {
			return "", err
		}
		r, err := e.Expand(pctx, ExpandOptions{Expr: strings.Join(c.args[i+1:], " ")})
		if err != nil {
			return "", err
		}
		return r.Final, nil
	case "expand-depth", "expand-keep":
		// 引数は 段数か名前 -- 式
		if len(c.args) < 3 || c.args[1] != "--" {
			return "", errors.New("want N|NAMES -- EXPR")
		}
		o := ExpandOptions{Expr: strings.Join(c.args[2:], " ")}
		if c.query == "expand-depth" {
			o.Depth, _ = strconv.Atoi(c.args[0])
		} else {
			o.Keep = []string{c.args[0]}
		}
		r, err := e.Expand(ctx, o)
		if err != nil {
			return "", err
		}
		return r.Final, nil
	case "expand", "expand-at", "expand-alts":
		o := ExpandOptions{Expr: strings.Join(c.args, " ")}
		if c.query == "expand-at" {
			f, l, _ := strings.Cut(arg(0), ":")
			n, _ := strconv.Atoi(l)
			o = ExpandOptions{File: f, Line: n}
		}
		r, err := e.Expand(ctx, o)
		if err != nil {
			return "", err
		}
		if c.query != "expand-alts" {
			return r.Final, nil
		}
		var xs []string
		for _, ch := range r.Choices {
			for _, a := range ch.Alts {
				if a.Used {
					xs = append(xs, ch.Name+":"+a.File+":"+strconv.Itoa(a.Line))
				}
			}
		}
		return setString(xs), nil
	case "def-in":
		r, err := e.Definition(ctx, arg(0), "", arg(1))
		if err != nil {
			return "", err
		}
		if len(r.Hits) == 0 {
			return "none", nil
		}
		return r.Hits[0].File, nil
	}
	if run, ok := extraScenarioCases[c.query]; ok {
		return run(e, c)
	}
	return "", os.ErrInvalid
}

// scenarioFields は members の期待の書き方（`name[16]`、`flags:3`、`f:fp`、`d:COND`、`u{i,c[6]}`）。
func scenarioFields(fs []Field) []string {
	var out []string
	for _, f := range fs {
		t := f.Name
		for i, a := range f.Array {
			switch {
			case a == "":
				t += "[]"
			case i < len(f.ArrayLen) && f.ArrayLen[i] >= 0:
				t += "[" + strconv.FormatInt(f.ArrayLen[i], 10) + "]"
			default:
				t += "[" + a + "]"
			}
		}
		if f.Bits != "" {
			t += ":" + f.Bits
		}
		if f.FuncPtr {
			t += ":fp"
		}
		if len(f.Cond) > 0 {
			t += ":" + strings.ReplaceAll(strings.Join(f.Cond, "&&"), " ", "-")
		}
		if len(f.Fields) > 0 {
			t += "{" + strings.Join(scenarioFields(f.Fields), ",") + "}"
		}
		out = append(out, t)
	}
	return out
}

// scenarioProfile は場面の引数（cfg:FILE、-DNAME[=V]、-UNAME）をビルドの設定にする。
func scenarioProfile(args []string, onlyBuilt bool) ProfileSpec {
	sp := ProfileSpec{OnlyBuilt: onlyBuilt, NoDefault: true}
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "cfg:"):
			sp.Configs = append(sp.Configs, strings.TrimPrefix(a, "cfg:"))
		case strings.HasPrefix(a, "-D"):
			// 値は -DNAME:V と書く（= は want の区切りなので書けない）
			sp.Defines = append(sp.Defines, strings.Replace(strings.TrimPrefix(a, "-D"), ":", "=", 1))
		case strings.HasPrefix(a, "-U"):
			sp.Undefs = append(sp.Undefs, strings.TrimPrefix(a, "-U"))
		}
	}
	return sp
}

func runProfileCase(e *Engine, c scenarioCase) (string, error) {
	n := 1
	if c.query == "path-built" {
		n = 2
	}
	if len(c.args) < n {
		return "", errors.New("missing arguments")
	}
	ctx, err := e.WithProfile(context.Background(), scenarioProfile(c.args[n:], c.query != "callers-profile" && c.query != "ifdef-profile" && c.query != "raises-profile"))
	if err != nil {
		return "", err
	}
	switch c.query {
	case "callers-built", "callers-profile":
		r, err := e.Callers(ctx, c.args[0], "", "", 1)
		if err != nil {
			return "", err
		}
		var rows []string
		for _, x := range r.Callers {
			if c.query == "callers-built" {
				rows = append(rows, x.Func)
				continue
			}
			b := "-"
			if x.Cond != nil && x.Cond.Built != "" {
				b = x.Cond.Built
			}
			rows = append(rows, x.Func+":"+b)
		}
		return setString(rows), nil
	case "callees-built":
		r, err := e.Callees(ctx, CalleesOptions{Word: c.args[0]})
		if err != nil {
			return "", err
		}
		var names []string
		for _, x := range r.Callees {
			names = append(names, x.Name)
		}
		return setString(names), nil
	case "refs-built":
		r, err := e.References(ctx, RefOptions{Word: c.args[0]})
		if err != nil {
			return "", err
		}
		var fs []string
		for _, x := range r.Refs {
			fs = append(fs, x.Func)
		}
		return setString(fs), nil
	case "impact-built":
		r, err := e.Impact(ctx, ImpactOptions{Word: c.args[0], Depth: 3})
		if err != nil {
			return "", err
		}
		return setString(impactNames(r)), nil
	case "raises-profile":
		r, err := e.Raises(ctx, RaisesOptions{Word: c.args[0]})
		if err != nil {
			return "", err
		}
		var rows []string
		for _, g := range r.Groups {
			for _, s := range g.Sites {
				b := "-"
				if s.Cond != nil && s.Cond.Built != "" {
					b = s.Cond.Built
				}
				rows = append(rows, s.Call+":"+strconv.Itoa(s.Line)+":"+b)
			}
		}
		return setString(rows), nil
	case "path-built":
		r, err := e.Path(ctx, c.args[0], c.args[1], 0, "")
		if err != nil {
			return "", err
		}
		if !r.Found {
			return "none", nil
		}
		var chain []string
		for _, s := range r.Path {
			chain = append(chain, s.Func)
		}
		return strings.Join(chain, ">"), nil
	}
	// ifdef-profile
	f, l, ok := strings.Cut(c.args[0], ":")
	line, _ := strconv.Atoi(l)
	if !ok || line < 1 {
		return "", errors.New("want FILE:LINE")
	}
	r, err := e.Ifdef(ctx, f, line)
	if err != nil {
		return "", err
	}
	if r.Profile == nil {
		return "no-profile", nil
	}
	var names []string
	for _, b := range r.Profile.By {
		name, _, _ := strings.Cut(strings.Fields(b)[0], "=")
		names = append(names, name)
	}
	return r.Profile.State + ":" + strings.Join(names, ","), nil
}

// orDash は空の値を - にする（want の行は空白で区切るので、空を書けない）。
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
