package search

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/model"
)

const (
	_directCallerLimitPerCall   = 50 // 直接呼び出し（`foo()`）の上限
	_indirectCallerLimitPerCall = 30 // 間接呼び出し（`.ops = &foo`）の上限
	_callerTotalCap             = 80 // 1リクエストで返す呼び出し元の全体上限
)

// CallSite はコール関係の1件。
type CallSite struct {
	Func     string `json:"func"`      // 関数名
	File     string `json:"file"`      // ファイルパス
	Line     int    `json:"line"`      // 関数定義行（1-indexed）
	CallLine int    `json:"call_line"` // 実際の呼び出し行（callersのみ）
	Indirect bool   `json:"indirect"`  // 関数ポインタ経由の参照
	// Table は Func が関数ではなくファイルスコープの初期化子（関数ポインタの表など）の
	// 変数名であること。Line はその初期化子の開始行
	Table bool `json:"table,omitempty"`
	// Grammar は Func が関数ではなく、yacc / lex の規則のアクション（grammar.go）であること。
	// Func は規則の名前（lex はパターン）、Line はアクションの開始行
	Grammar bool   `json:"grammar,omitempty"`
	Assign  bool   `json:"assign,omitempty"` // その語へ書き込んでいる行
	Text    string `json:"text,omitempty"`   // 呼び出し行のソース（呼び出しか否かを呼び出し側で判断できるように）
	// More は呼び出し元一覧で関数ごとに 1 件へまとめたとき、同じ関数の中のほかの呼び出しの行
	More []int `json:"more,omitempty"`
}

// _callSiteTextMax は返す呼び出し行の最大長。
// 判断材料として十分で、かつ AI クライアントのトークンを浪費しない長さ。
const _callSiteTextMax = 200

func callSiteText(lines []string, line int) string {
	if line < 1 || line > len(lines) {
		return ""
	}
	t := strings.TrimSpace(lines[line-1])
	if len(t) > _callSiteTextMax {
		t = t[:_callSiteTextMax] + "…"
	}
	return t
}

var reCalleeFunc = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*\(`)

// 関数ポインタの宣言 `void (*cb)(const SSL *, int)` とキャスト
// `*(int (**)(SSL *, void *))parg` は呼び出しではないが、字面は `識別子(` なので
// 型名が呼び先として拾われる（実測: openssl の ssl3_read_bytes の callee に
// `void`、ssl3_ctx_ctrl に `int` が出ていた）。型名の位置だけを除く。
// 型名の一覧で弾かず形で弾くのは、独自 typedef を型に使った宣言にも効かせるため。
// 名前を任意にしているのは、キャストと引数の宣言では名前が無いことがあるため。
// 末尾を [(\[] にしているのは、ポインタ配列へのキャスト (unsigned char (*)[16]) も
// 同じ形で型名が拾われるため。
var reFuncPtrDecl = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*\(\s*\*+\s*(?:[A-Za-z_]\w*)?(?:\s*\[[^\]]*\])*\s*\)\s*[(\[]`)

// reMemberCall は呼び先名の直前が `->` / `.` で終わっているか、つまり
// `s->method->ssl_read(` `ops.read(` のように構造体メンバを呼んでいるかを見る。
// C にメソッドは無いので、メンバを `(` で呼ぶ形は必ず関数ポインタ経由になる。
// 字面だけで決まり、推定を含まない。
// 第1群は受け手の式（`s->method` / `ops[i]`）。識別子と添字の連鎖だけを取り、
// `get(s)->read(` のように括弧を含むときは空にする（呼び出しの戻り値は
// 名前で追えないので、あるように見せない）。
var reMemberCall = regexp.MustCompile(`(?:([A-Za-z_]\w*(?:\[[^\]]*\])*(?:\s*(?:->|\.)\s*[A-Za-z_]\w*(?:\[[^\]]*\])*)*)\s*)?(?:->|\.)\s*$`)

// 構造体変数名: identifier = { や identifier[] = { のパターン
var reStructVarName = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*(?:\[[^\]]*\]\s*)*=\s*\{?\s*$`)

// C 系キーワード（関数呼び出しと誤認しないよう除外）
var ctKeywords = map[string]bool{
	"if": true, "else": true, "while": true, "for": true, "switch": true,
	"return": true, "sizeof": true, "typeof": true, "alignof": true,
	"defined": true, "offsetof": true, "case": true, "do": true,
	"catch": true, "throw": true, "new": true, "delete": true,
}

// FindCallers は word を呼び出している関数一覧を返す（最大50件直接 + 30件間接）。
// 第2戻り値は上限で打ち切ったか。false を返せた場合だけ「これで全部」と言える。
func FindCallers(ctx context.Context, word, dir, glob string) ([]CallSite, bool, error) {
	quoted := regexp.QuoteMeta(word)

	// 直接呼び出し: word(
	directOpts := Options{
		Pattern:       `\b` + quoted + `\s*\(`,
		Dir:           dir,
		FileGlob:      glob,
		Regex:         true,
		CaseSensitive: true,
		ContextLines:  -1,
		MaxPerFile:    500,
	}
	direct, err := SearchHits(ctx, directOpts)
	if err != nil {
		return nil, false, err
	}
	directMatches := direct.Matches

	// 間接参照: word が ( を伴わない形（関数ポインタ代入など）
	// 直接呼び出しパターンにマッチしない行のみ対象
	indirectOpts := Options{
		Pattern:       `\b` + quoted + `\b`,
		Dir:           dir,
		FileGlob:      glob,
		Regex:         true,
		CaseSensitive: true,
		ContextLines:  -1,
		MaxPerFile:    300,
	}
	// 間接参照の失敗も返す。捨てると、直接呼び出しだけの一覧が全部に見える
	indirect, err := SearchHits(ctx, indirectOpts)
	if err != nil {
		return nil, false, err
	}
	indirectMatches := indirect.Matches

	reDirectWord := regexp.MustCompile(`\b` + quoted + `\s*\(`)
	reDeclWord := regexp.MustCompile(`\b` + quoted + `\s*\(.*\)`) // 宣言行除外用

	var results []CallSite
	// 1ファイルの上限で rg が切ったなら、そのファイルの残りは見ていない
	truncated := direct.Truncated || indirect.Truncated
	seen := map[string]int{} // "func\x00file" → results の位置（上限で入れなかったら -1）

	code := codeOnlyCache{}
	collect := func(matches []model.Match, indirect bool) {
		limit := _directCallerLimitPerCall
		if indirect {
			limit = _indirectCallerLimitPerCall
		}
		for _, m := range matches {
			if len(results) >= _callerTotalCap {
				truncated = true
				break
			}
			lines, err := CachedLines(m.File)
			if err != nil {
				continue
			}
			// コメント内・文字列内だけの出現は呼び出しではない
			if !code.mentionsInCode(m.File, lines, m.Line, word) {
				continue
			}
			lineText := ""
			if m.Line >= 1 && m.Line <= len(lines) {
				lineText = lines[m.Line-1]
			}
			if indirect {
				// 直接呼び出しが含まれる行はスキップ（直接呼び出し側で処理済み）
				if reDirectWord.MatchString(lineText) {
					continue
				}
				// 関数定義行（戻り値型 + 関数名(引数)）はスキップ
				if reDeclWord.MatchString(lineText) {
					continue
				}
			}
			sp, _ := code.containingSpan(m.File, lines, m.Line)
			funcName, defLine := sp.Name, sp.Start
			if funcName == "" || funcName == word {
				continue
			}
			// `struct word map;` や `->word` だけの行は関数の使用ではない
			if NotFunctionUse(codeLineAt(code, m.File, lines, m.Line, lineText), word, false) {
				continue
			}
			key := funcName + "\x00" + m.File
			if k, dup := seen[key]; dup {
				if k >= 0 {
					addMoreCall(&results[k], m.Line)
				}
				continue
			}
			seen[key] = -1
			count := 0
			for _, r := range results {
				if !r.Indirect {
					count++
				}
			}
			if !indirect && count >= limit {
				truncated = true
				continue
			}
			indirectCount := 0
			for _, r := range results {
				if r.Indirect {
					indirectCount++
				}
			}
			if indirect && indirectCount >= limit {
				truncated = true
				continue
			}
			seen[key] = len(results)
			results = append(results, CallSite{
				Func:     funcName,
				File:     m.File,
				Line:     defLine,
				CallLine: m.Line,
				Indirect: indirect,
				Grammar:  sp.Grammar,
				Text:     callSiteText(lines, m.Line),
			})
		}
	}

	collect(directMatches, false)
	collect(indirectMatches, true)
	return results, truncated, nil
}

func matchesAnyGlob(name string, globs []string) bool {
	for _, g := range globs {
		// パス付き glob（src/*.c）はベース名だけでは判定できないので、
		// パターン末尾のファイル名部分で見る
		if i := strings.LastIndexAny(g, `/\`); i >= 0 {
			g = g[i+1:]
		}
		// rg の --iglob と同じく大文字小文字を区別しない（Windows の MAIN.C）
		if ok, _ := filepath.Match(strings.ToLower(g), strings.ToLower(name)); ok {
			return true
		}
	}
	return false
}

// MarkIndirectCalls は呼び出し行の字面を見て、関数ポインタ経由の参照に印を付ける。
// 索引は「参照」としか言わないので、`foo(` の形で呼んでいるのか
// `.ops = foo` のように渡しているだけなのかはここで判定する。
// 区別が付かないと、呼び出し関係を辿っているつもりでテーブル登録を辿ってしまう。
func MarkIndirectCalls(sites []CallSite, word string) {
	reCall := regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\s*\(`)
	for i := range sites {
		sites[i].Indirect = !reCall.MatchString(sites[i].Text)
	}
}

// CalleeHit は FindCallees が返す 1 件。重複名は最初の出現行を採用する。
type CalleeHit struct {
	Name     string `json:"name"`
	CallLine int    `json:"call_line"`      // 呼び出し行（1-indexed）
	Kind     string `json:"kind,omitempty"` // 索引で確認できた種別（"func" / "define" 等）
	Text     string `json:"text,omitempty"` // 呼び出し行のソース（callers と同じ判断材料を渡す）
	// Indirect は構造体メンバを呼ぶ形（`s->method->ssl_read(`）。呼び先は
	// メンバに入っている関数で、名前からは決まらない。印が無いと同名の
	// 別関数に解決されて、辿っているつもりで別の実装を読むことになる
	Indirect bool `json:"indirect,omitempty"`
	// Receiver はメンバの持ち主の式（`s->method`）。何が入るかを追う起点。
	// 呼び出しの戻り値など名前で追えない形のときは空
	Receiver string `json:"receiver,omitempty"`
	// Subscript は配列の要素を呼ぶ形（`tbl[i](x)`、`p->tbl[i](x)`）。行き先は配列の中身
	Subscript bool `json:"subscript,omitempty"`
}

// _calleeKindLookupMax は種別を照会する候補数の上限（1 件につき tags を 1 回引く）。
const _calleeKindLookupMax = 200

// FindCallees は line を含む関数が呼んでいる候補を返す。
// root に ctags 索引があれば種別（func / define 等）を付与する。
//
// 索引に無い候補も落とさないこと: カーネルの btrfs_header_owner や
// folio_test_dirty のようにマクロで生成される API は索引に現れないが、
// 実在する呼び出しである。索引の不在は「存在しない」ではなく「未知」を意味する。
// 第2戻り値は解決した「囲む関数」の名前。どの関数の呼び先を出したのかを
// 利用者に見せるために返す。カーソル位置の語ではなく囲む関数を使うので、
// 名前を出さないと `bar()` の中の `foo()` の上で実行したときに
// `foo` の呼び先だと誤解される。
func FindCallees(_ context.Context, file string, line int, root string) ([]CalleeHit, string, bool, error) {
	lines, err := CachedLines(file)
	if err != nil {
		return nil, "", false, err
	}
	// 関数の途中の行を渡されても答えられるようにする。読んでいる最中に
	// 「この関数は何を呼んでいるか」を聞くとき、カーソルは本体の中にある
	funcName := ""
	code := codeOnlyLines(lines)
	if sp, ok := enclosingSpan(fileSpans(file, code), line); ok {
		// 範囲が分かっているなら、その中の `{` から閉じまでを見る。Start から
		// ブロックを切り出し直すと、直前に `DECLARE_X(...)` のようなマクロ呼び出しが
		// 続いているとき Start がそこまで遡っていて、`{` が探索範囲（20 行）の外に
		// 出て「プロトタイプ」と判定される（実測: openssl engines/e_padlock.c の
		// padlock_ciphers は 17 行のマクロ呼び出しの後にあり、呼び先が 0 件だった）
		first := BodyOpenLine(code, sp.Start, sp.End)
		last, truncated := sp.End, false
		if last-first+1 > analysisBlockMaxLines {
			last, truncated = first+analysisBlockMaxLines-1, true
		}
		return annotateCalleeKinds(scanCallees(lines, first, last), root), sp.Name, truncated, nil
	}
	// 走査器が関数を認識できない行（マクロで定義された関数など）は、その行から
	// ブロックを切り出して見る。
	// 表示用の 200 行上限だと 500 行級の関数で後半の呼び出しが黙って消える。
	// 一覧は全件そろっていることに意味があるので解析用の上限で切り出し、
	// それでも足りなければ打ち切ったことを返す
	body, truncated := extractBraceBlockN(lines, line, analysisBlockMaxLines)
	if body == "" {
		return nil, funcName, false, nil
	}

	// 本体が始まる { より前はシグネチャ。ここを走査すると関数自身が自分の
	// 呼び出し先になり、sparse 注釈や引数の型名まで候補に混ざる。
	bodyLines := strings.Split(body, "\n")
	bodyStart := 0
	for i, l := range bodyLines {
		if strings.Contains(l, "{") {
			bodyStart = i
			break
		}
	}
	// body の i 行目は元ファイルの (line + i) 行目に対応する
	// （extractBraceBlock は startLine から順に行を append する）。
	result := scanCallees(lines, line+bodyStart, line+len(bodyLines)-1)
	return annotateCalleeKinds(result, root), funcName, truncated, nil
}

// FindCalleesInRange は startLine〜endLine（1 始まり・両端含む）の行にある呼び出しを返す。
// 囲む関数を走査器が認識できないとき（マクロで定義された関数、#ifdef でブレースの
// 対応が崩れる関数）の出口で、どこを見るかは呼び出し側が決める。関数の一部だけ
// （1 つの分岐、1 つの case）を見るのにも使う。
func FindCalleesInRange(file string, startLine, endLine int, root string) ([]CalleeHit, bool, error) {
	lines, err := CachedLines(file)
	if err != nil {
		return nil, false, err
	}
	if startLine < 1 {
		startLine = 1
	}
	if endLine > len(lines) {
		endLine = len(lines)
	}
	truncated := false
	if endLine-startLine+1 > analysisBlockMaxLines {
		endLine, truncated = startLine+analysisBlockMaxLines-1, true
	}
	return annotateCalleeKinds(scanCallees(lines, startLine, endLine), root), truncated, nil
}

// scanCallees は firstLine〜lastLine（1 始まり・両端含む）から呼び出しを拾う。
// 判定はコード部分だけで行う: ブロックコメントや文字列内の foo() を拾わない。
func scanCallees(lines []string, firstLine, lastLine int) []CalleeHit {
	return scanCalleesIn(lines, codeOnlyLines(lines), firstLine, lastLine)
}

// scanCalleesIn は scanCallees の本体。code は lines から作ったコードだけの行
// （ファイルの関数を全部見るときに、1 回だけ作って使い回す）。
func scanCalleesIn(lines, code []string, firstLine, lastLine int) []CalleeHit {
	seen := map[string]bool{}
	var result []CalleeHit
	for ln := firstLine; ln <= lastLine; ln++ {
		srcIdx := ln - 1
		if srcIdx < 0 || srcIdx >= len(code) {
			continue
		}
		l := code[srcIdx]
		declType := map[int]bool{}
		for _, m := range reFuncPtrDecl.FindAllStringSubmatchIndex(l, -1) {
			declType[m[2]] = true // 型名の開始位置
		}
		for _, m := range reCalleeFunc.FindAllStringSubmatchIndex(l, -1) {
			if declType[m[2]] {
				continue
			}
			name := l[m[2]:m[3]]
			if ctKeywords[name] {
				continue
			}
			hit := CalleeHit{
				Name:     name,
				CallLine: ln,
				Text:     callSiteText(lines, ln),
			}
			// 重複は名前と形の組で見る。`read(fd)` と `f_op->read(` は同じ名前でも
			// 別の呼び先なので、片方を先に見たからといってもう片方を捨てない。メンバーの
			// 呼び出しは持ち主の式も見る（`dev->bus->probe(` と `drv->probe(` は別の表）
			key := name
			if mm := reMemberCall.FindStringSubmatch(l[:m[2]]); mm != nil {
				hit.Indirect = true
				hit.Receiver = strings.Join(strings.Fields(mm[1]), "")
				key = "->" + hit.Receiver + "." + name
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			result = append(result, hit)
		}
		for _, c := range exprCallsIn(l) {
			key := c.name
			if c.member {
				key = "->" + c.receiver + "." + c.name
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			result = append(result, CalleeHit{Name: c.name, CallLine: ln, Text: callSiteText(lines, ln),
				Indirect: c.member, Receiver: c.receiver, Subscript: c.subscript})
		}
	}
	return result
}

// annotateCalleeKinds は ctags 索引で分かる範囲の種別を付ける（候補は落とさない）。
func annotateCalleeKinds(hits []CalleeHit, root string) []CalleeHit {
	if root == "" || len(hits) == 0 || len(hits) > _calleeKindLookupMax || !CtagsIndexed(root) {
		return hits
	}
	for i := range hits {
		defs, err := CtagsFindDefinitions(hits[i].Name, root)
		if err != nil || len(defs) == 0 {
			continue
		}
		if !hits[i].Indirect {
			// 同じ名前にマクロと関数の両方があるときは関数とする。コールツリーは
			// 既定でマクロを隠すので、索引の先頭がたまたま #define だと本物の
			// 関数呼び出しが一覧から消える（実測: openssl の tags で 107 名、
			// linux drivers/scsi で 32 名が両方の種別を持つ）
			hits[i].Kind = defs[0].Kind
			for _, d := range defs {
				if d.Kind == "func" {
					hits[i].Kind = "func"
					break
				}
			}
			continue
		}
		// メンバ呼び出しの名前で索引を引くと、同名の関数（`read`）が先に立つ。
		// その種別を付けると「関数 read を呼んでいる」と読めてしまうので、
		// メンバとして索引にあるときだけ member と言い、無ければ空のままにする
		for _, d := range defs {
			if d.Kind == "member" {
				hits[i].Kind = "member"
				break
			}
		}
	}
	return hits
}
