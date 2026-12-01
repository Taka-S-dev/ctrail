package search

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// RefQuery は「word はどこで使われているか」の問い合わせ。
//
// 参照一覧と呼び出し元一覧は同じ索引を引くが、要求が違う。参照は使われている
// 箇所をすべて知りたい。呼び出し元は「どの関数から」を知りたいので、囲む関数が
// 特定できる箇所だけを関数ごとに1件へまとめる。
//
// 以前はこの2つが別々に索引と ripgrep を呼び、フォールバックの条件も絞り込みの
// 適用範囲も食い違っていた。囲む関数の解決が壊れたとき、片方は黙って
// ripgrep へ降格して成立し、片方は 0 件になる、という形で症状が分かれた。
type RefQuery struct {
	Word  string
	Root  string // 索引を引く位置（プロジェクトルート）
	Scope string // 結果を絞る範囲。空ならルート全体
	Glob  string // 含めるファイル。空なら全部
	Limit int
	// Filter は絞り込み条件。空白区切りで AND、先頭の - は除外、
	// path: / file: はパスだけに掛かる（grep の絞り込みバーと同じ語彙）。
	// それ以外の語はパス・囲む関数名・ソース行のどれかに当たれば一致。
	Filter string
	// CallersOnly は呼び出し元一覧用。囲む関数が要る＆関数ごとに1件へまとめる。
	CallersOnly bool
	// AssignOnly はその語へ書き込んでいる行だけに絞る。書き込むと分かっている呼び出し
	// （WRITE_ONCE、atomic_set、memcpy の宛先、本体で書き込む #define）に渡している行も含む。
	AssignOnly bool
	// MayWrite を渡すと、AssignOnly のときに「書くかもしれない」行（アドレスを本体の分からない
	// 関数へ渡す、など）を落とさずにここへ集める。書き込みの一覧とは別に数える
	MayWrite *MayWrites
	// ReadOnly はその語を読んでいる行（読み出し・++ などの読み書き・アドレスを取る &）だけに
	// 絞る。AssignOnly の裏返し（Accesses を見よ）
	ReadOnly bool
	// Keep を渡すと、まとめる前（GroupRefSites）にそれが true の行だけを残す
	// （呼び出し側の判定: 受け手の型で絞る、など）。
	Keep func(CallSite) bool
	// NoIndex は索引を使わず ripgrep だけで引く（利用者が明示的に指定したとき）。
	NoIndex bool
	// Timing を渡すと、どの段階に時間を使ったかを書き込む。遅い環境
	// （EDR 入りの社用機・ネットワークドライブ等）は手元で再現できないので、
	// 現地で 1 回動かせば原因を切り分けられる数字を応答に載せるためにある。
	Timing *RefTiming
	// Total を渡すと、上限で切る前の件数が分かったときに書き込む（分からなければ -1）。
	// 打ち切った一覧に「N of TOTAL」と添えるため。数えるためだけに残りを解決はしない
	Total *int
}

// MayWrites は書き込みに絞ったとき、書き込みとは言えないが書くかもしれない行。
type MayWrites struct {
	Sites []CallSite // 上限（RefQuery.Limit）までの行
	Total int        // 上限で切る前の数
}

// RefTiming は参照検索1回の内訳。
type RefTiming struct {
	IndexMS   int64 // global の呼び出し（初回はプロセス起動経路の検出込み）
	ResolveMS int64 // ファイルを読んで囲む関数を解決した時間
	ScanMS    int64 // ripgrep 降格時の全木走査
	RawHits   int   // 索引が返した生ヒット数
	FilesRead int   // 解決で開いたファイル数
}

// FindRefSites は索引で引き、答えられなければ ripgrep に落ちる。
// 第2戻り値はどちらが答えたか、第3戻り値は上限で打ち切ったか。
func FindRefSites(ctx context.Context, q RefQuery) ([]CallSite, string, bool, error) {
	if q.Limit <= 0 {
		q.Limit = 100
	}
	if q.Scope == "" {
		q.Scope = q.Root
	}
	if q.Total != nil {
		*q.Total = -1
	}
	if q.Glob == "" {
		// C/C++ の参照の一覧なので、文章や生成物（.pod、cscope.out、.html）の中の名前は数えない
		// アセンブリ（.S）からの呼び出し（Linux の head_64.S の call start_kernel）も参照
		q.Glob = SourceGlob + ",*.S"
	}
	w := WritersFor(q.Root)
	if !q.NoIndex && GtagsAvailable(q.Root) {
		t0 := time.Now()
		hits, err := gtagsRawRefs(ctx, q.Word, q.Root)
		if q.Timing != nil {
			q.Timing.IndexMS = time.Since(t0).Milliseconds()
			q.Timing.RawHits = len(hits)
		}
		if err == nil && len(hits) > 0 {
			// 絞り込みと上限は解決の前に掛ける。解決はヒットのあるファイルを
			// 読む処理なので、後ろに置くと索引が返した全件ぶん働いてしまう。
			// 先に掛ければ、絞り込みは索引が返した全件に届く（手元だけで絞ると
			// 取ってこなかった範囲は出てこない）。
			// ただし解決前に分かるのはパスと行の字面だけで、囲む関数名はまだ
			// 無い。肯定の語は関数名にだけ当たることがある（SSL3_RT_ALERT の
			// 参照を read で絞って dtls1_read_bytes の行を残したい）ので、
			// 解決前に落とせるのは除外語と path: だけ。肯定の語は解決後に
			// 関数名を含めて掛け直す。予算で切る前に、パスか行で既に当たって
			// いる行を前へ出す: 関数名でしか当たらない行は予算の内側でしか
			// 見つからないが、字面で当たる行は索引の全件に届いたままになる
			hits = filterRawRefs(hits, q.Scope, q.Glob, nil)
			// 絞り込みで 0 件になったら、それが答え。索引は語の参照を全量返して
			// いるので、rg へ落としても同じ 0 件のために全木を読み直すだけ
			// （openssl の SSL_free を一致しない語で絞ると 65 秒待たされた。
			// 入力欄は 1 打ごとに問い合わせるので、打ち間違い 1 回でそうなる）
			terms := parseRefFilter(q.Filter)
			narrowed := len(terms) > 0 && len(hits) > 0
			hits = filterRawRefs(hits, "", "", preResolveTerms(terms))
			hits = sureMatchesFirst(hits, terms)
			// 代入だけに絞るのも予算で切る前に済ませる。切ってから絞ると、
			// 先頭が読み出しで埋まっている語で「0 件・打ち切りあり」が返る
			// （openssl の hand_state で実際に起きた。代入は数百件あるのに、
			// 索引順で先頭 200 件が switch の比較で埋まっていた）
			if q.AssignOnly {
				var may []DefHit
				hits, may = keepWriteRaw(hits, q.Word, w)
				if q.MayWrite != nil {
					q.MayWrite.Total = len(may)
					if len(may) > q.Limit {
						may = may[:q.Limit]
					}
					q.MayWrite.Sites = keepMatchingSites(ResolveRefSites(may, q.Word), terms)
				}
			}
			if q.ReadOnly {
				hits = keepRawLines(hits, func(text string) bool { return readsLine(text, q.Word, w) })
			}
			budget := q.Limit * 2
			if q.CallersOnly {
				budget = q.Limit * 20 // 関数ごとに1件へ畳むぶんの余裕
			}
			cut := false
			// 書き込みだけに絞った生ヒットは、コメント・文字列を落とした行で判定済み
			// なので、解決後もほぼ減らない。肯定の語は関数名で解決後に削るので数えない
			rawTotal := -1
			if (q.AssignOnly || q.ReadOnly) && !hasPositiveTerms(terms) {
				rawTotal = len(hits)
			}
			if len(hits) > budget {
				hits, cut = hits[:budget], true
			}
			var sites []CallSite
			t1 := time.Now()
			if q.CallersOnly {
				// 解決（ファイル読み + 関数範囲の走査）が一覧の主コスト。
				// 全ヒットを解決してから上限で切ると、上限の 20 倍を先に
				// 払うことになる（実測: linux の kfree で 3.9s、畳みながら
				// 止めれば参照一覧と同等まで落ちる）。
				var full bool
				var files int
				sites, full, files = resolveCallerSites(hits, q.Word, q.Limit)
				cut = cut || full
				if q.Timing != nil {
					q.Timing.FilesRead = files
				}
			} else {
				sites = ResolveRefSites(hits, q.Word)
			}
			if q.Timing != nil {
				q.Timing.ResolveMS = time.Since(t1).Milliseconds()
			}
			if len(terms) > 0 {
				sites = keepMatchingSites(sites, terms)
			}
			MarkIndirectCalls(sites, q.Word)
			markAssignmentsWith(sites, q.Word, w)

			// 呼び出し元は 0 件でも索引の答えとして返す（0 件 = 呼び出し元
			// なし）。参照一覧は従来どおり rg へ落ちる — 索引対象外の
			// ファイル種別からの参照がありえるのは、任意の行を拾う参照の側。
			// 「書き込みだけ」と「絞り込みで 0 件」も降格しない: 索引の参照の中に
			// 代入の形・一致する行が無いのが答えで、rg で全木を読み直しても同じ
			// 0 件が返るだけ（openssl の ssl_read で実測: 索引 10ms に対し rg の
			// 再走査は cold 118 秒）。
			if len(sites) > 0 || q.CallersOnly || q.AssignOnly || q.ReadOnly || narrowed {
				if q.Total != nil && !q.CallersOnly {
					switch {
					case !cut:
						*q.Total = len(sites)
					case rawTotal >= 0:
						*q.Total = rawTotal
					}
				}
				sites, truncated := capSites(sites, q.Limit)
				return sites, "gtags", truncated || cut, nil
			}
		}
	}

	// 索引が無い・引けない場合だけ ripgrep へ降格する。「索引は参照を返したが
	// 呼び出し元の形に整えると 0 件」は降格しない — 索引の参照は全量なので、
	// rg の再走査が足せるのは索引対象外ファイルの分だけで、実測ではそこに
	// 生成 HTML の誤パースが混ざった。0 件は「呼び出し元なし」という答え。
	t2 := time.Now()
	if q.CallersOnly {
		sites, truncated, err := FindCallers(ctx, q.Word, q.Scope, q.Glob)
		if q.Timing != nil {
			q.Timing.ScanMS = time.Since(t2).Milliseconds()
		}
		return sites, "rg", truncated, err
	}
	sites, truncated, err := rgRefSites(ctx, q.Word, q.Scope, q.Glob, q.Limit,
		parseRefFilter(q.Filter), q.AssignOnly, q.ReadOnly, w, q.MayWrite)
	if q.Timing != nil {
		q.Timing.ScanMS = time.Since(t2).Milliseconds()
	}
	return sites, "rg", truncated, err
}

// keepWriteRaw は解決前の生ヒットを「その語へ書き込んでいる行」だけに削る。2 つ目の戻り値は
// 書くかもしれないだけの行（アドレスを本体の分からない関数へ渡す、など）。
// 判定はコメント・文字列を落とした行で行う（生の行だと `printf("x = %d")` の
// 書式文字列が代入に見える）。
func keepWriteRaw(hits []DefHit, word string, w *Writers) (sure, may []DefHit) {
	re := assignMatcher(word)
	code := codeOnlyCache{}
	sure = hits[:0:0]
	for _, h := range hits {
		text := h.Text
		if lines, err := CachedLines(h.File); err == nil {
			text = codeLineAt(code, h.File, lines, h.Line, h.Text)
		}
		s, m := w.lineWrites(text, word, re)
		switch {
		case s:
			sure = append(sure, h)
		case m:
			may = append(may, h)
		}
	}
	return sure, may
}

// keepRawLines は解決前の生ヒットを、コメント・文字列を落とした行が match に当たるものだけに削る。
func keepRawLines(hits []DefHit, match func(string) bool) []DefHit {
	code := codeOnlyCache{}
	out := hits[:0:0]
	for _, h := range hits {
		text := h.Text
		if lines, err := CachedLines(h.File); err == nil {
			text = codeLineAt(code, h.File, lines, h.Line, h.Text)
		}
		if match(text) {
			out = append(out, h)
		}
	}
	return out
}

// keepCallers は呼び出し元一覧の形に整える。同じ関数からの複数の参照を1件に
// まとめ、自分自身への参照とプロトタイプ宣言を除く。
//
// 囲む関数が無い（ファイルスコープの）参照は、宣言でなければ「登録箇所」として
// 残す。関数ポインタのテーブルで登録される関数（メソッドテーブル・ops 構造体）は
// 参照がテーブルの初期化子と宣言しか無く、以前はここで全滅して ripgrep の全木
// 走査へ降格していた（実測: openssl の ssl3_read_bytes で 46ms → 1.85s、しかも
// rg が返したのは doxygen 生成 HTML を誤パースした偽の呼び出し元だった）。
// 登録箇所こそが「誰が呼ぶのか」への答えで、索引はそれを最初から持っている。
func keepCallers(sites []CallSite, word string) []CallSite {
	reDecl := callerDeclPattern(word)
	out := sites[:0:0]
	seen := map[string]int{}
	for _, s := range sites {
		key, ok := callerKey(&s, word, reDecl, s.Text)
		if !ok {
			continue
		}
		if k, dup := seen[key]; dup {
			addMoreCall(&out[k], s.CallLine)
			continue
		}
		seen[key] = len(out)
		s.More = nil
		out = append(out, s)
	}
	return out
}

// addMoreCall は、同じ関数の中の 2 つ目からの呼び出しの行を、まとめた 1 件に残す。
// 関数ごとに 1 件へ畳んでも、呼び出しの行は 1 つも落とさない（2 回目の呼び出しの
// 引数や条件が知りたいことがある）
func addMoreCall(s *CallSite, line int) {
	if line == s.CallLine {
		return
	}
	for _, l := range s.More {
		if l == line {
			return
		}
	}
	s.More = append(s.More, line)
}

// callerDeclPattern は「語の直後に ( 」= 宣言・定義行らしさの判定。テーブルの
// 登録は `ssl3_read_bytes,` のように ( を伴わないので、宣言だけが落ちる。
func callerDeclPattern(word string) *regexp.Regexp {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\s*\(`)
}

// reTraceEvent はトレースイベントを定義するマクロの行。
var reTraceEvent = regexp.MustCompile(`^\s*(?:TRACE_EVENT\w*|DEFINE_EVENT\w*|DECLARE_EVENT_CLASS\w*|DECLARE_TRACE\w*|DEFINE_TRACE\w*|TRACE_DEFINE_\w+)\s*\(`)

// callerKey は1件を呼び出し元一覧に残すか、残すなら重複排除のキーを返す。
// keepCallers と逐次版 resolveCallerSites の両方がここを通る（規則が2か所に
// あると必ずずれる）。ファイルスコープの登録箇所は行ごとに残し、指す行を
// 登録の行にする副作用も持つ。
// codeLine はその行のコメント・文字列を落としたもの。名前が関数を指していない出現だけの
// 行（`struct word map;`、`->word`）は、畳む前にここで外す（NotFunctionUse）。
func callerKey(s *CallSite, word string, reDecl *regexp.Regexp, codeLine string) (string, bool) {
	if s.Func == word {
		return "", false
	}
	if NotFunctionUse(codeLine, word, s.Func == "") {
		return "", false
	}
	if s.Func == "" {
		// 文法のファイルの、アクションの外での出現は、規則の並び（トークンや規則の名前）か
		// 前置きの宣言で、関数の登録ではない
		if IsGrammarFile(s.File) {
			return "", false
		}
		if reDecl.MatchString(s.Text) {
			return "", false // 関数の外で 語( の形 = プロトタイプ宣言・定義行
		}
		// トレースイベントの定義（`TRACE_EVENT(tcp_sendmsg_locked,`）は、その名前で
		// trace_ の付いた別の関数を作るだけで、関数を呼んでも登録してもいない
		if reTraceEvent.MatchString(s.Text) {
			return "", false
		}
		// 登録箇所は場所そのものが情報なので、行ごとに残す
		// （同じファイルに別のテーブルが並ぶことがある）
		s.Line = s.CallLine
		return s.File + ":" + strconv.Itoa(s.CallLine), true
	}
	return s.File + ":" + s.Func, true
}

// resolveCallerSites は生ヒットを畳みながら解決し、呼び出し元が limit 件
// そろった時点で止める。第2戻り値は「生ヒットを使い切る前に止めた」。
// 解決はファイル読み + コメント除去 + 関数範囲の走査で、一覧の主コストなので、
// 使わない解決はやらない。
// 第3戻り値は開いたファイル数（遅い環境の切り分け用: 解決が遅いのか、
// ファイルが多いのか、1ファイルが重いのかを分ける材料になる）。
func resolveCallerSites(hits []DefHit, word string, limit int) ([]CallSite, bool, int) {
	reDecl := callerDeclPattern(word)
	code := codeOnlyCache{}
	seen := map[string]int{}
	var out []CallSite
	for i, h := range hits {
		if len(out) >= limit {
			_ = hits[i] // まだ残っている = 打ち切り
			return out, true, len(code)
		}
		lines, err := CachedLines(h.File)
		if err != nil {
			continue
		}
		// 索引が古いと行がずれていて、次の絞り込みで正しいヒットまで落ちる。
		// 索引が覚えている行テキストで、絞り込む前に着地点を直す
		h.Line = HealLineIn(lines, h.Line, AnchorKey(h.Text))
		// 索引はコメント内の識別子も拾うので、コード部分に無い出現は落とす
		if !code.mentionsInCode(h.File, lines, h.Line, word) {
			continue
		}
		sp, _ := code.containingSpan(h.File, lines, h.Line)
		s := CallSite{Func: sp.Name, File: h.File, Line: sp.Start, Table: sp.Table, Grammar: sp.Grammar,
			CallLine: h.Line, Text: callSiteText(lines, h.Line)}
		key, ok := callerKey(&s, word, reDecl, codeLineAt(code, h.File, lines, h.Line, s.Text))
		if !ok {
			continue
		}
		if k, dup := seen[key]; dup {
			addMoreCall(&out[k], s.CallLine)
			continue
		}
		seen[key] = len(out)
		out = append(out, s)
	}
	return out, false, len(code)
}

// hasPositiveTerms は、解決後（囲む関数名が分かってから）に掛ける肯定の語があるか。
func hasPositiveTerms(terms []refTerm) bool {
	for _, t := range terms {
		if !t.neg && !t.pathOnly {
			return true
		}
	}
	return false
}

// refTerm は絞り込み条件1つぶん。
type refTerm struct {
	neg      bool
	pathOnly bool
	text     string
}

// parseRefFilter は絞り込み文字列を条件に分ける。語彙は grep の絞り込みバー・
// シンボルパネル・参照ピッカーの入力欄で共通にしてある。
func parseRefFilter(q string) []refTerm {
	var terms []refTerm
	for _, tok := range strings.Fields(q) {
		neg := strings.HasPrefix(tok, "-")
		body := strings.TrimPrefix(tok, "-")
		pathOnly := false
		for _, p := range []string{"path:", "file:"} {
			if len(body) > len(p) && strings.EqualFold(body[:len(p)], p) {
				body, pathOnly = body[len(p):], true
				break
			}
		}
		if body != "" {
			terms = append(terms, refTerm{neg: neg, pathOnly: pathOnly, text: strings.ToLower(body)})
		}
	}
	return terms
}

// filterRawRefs は解決前の生ヒットを、パス・glob・絞り込み条件で削る。
// 囲む関数はまだ分からないので、条件はパスとソース行に掛かる。
func filterRawRefs(hits []DefHit, scope, glob string, terms []refTerm) []DefHit {
	globs := splitGlobs(glob)
	scopePrefix := ""
	if scope != "" {
		scopePrefix = strings.ToLower(filepath.ToSlash(filepath.Clean(scope)))
		if !strings.HasSuffix(scopePrefix, "/") {
			scopePrefix += "/"
		}
	}
	out := hits[:0:0]
next:
	for _, h := range hits {
		path := strings.ToLower(filepath.ToSlash(filepath.Clean(h.File)))
		if scopePrefix != "" && !strings.HasPrefix(path, scopePrefix) {
			continue
		}
		if len(globs) > 0 && !matchesAnyGlob(filepath.Base(h.File), globs) {
			continue
		}
		both := path + " " + strings.ToLower(h.Text)
		for _, t := range terms {
			hay := both
			if t.pathOnly {
				hay = path
			}
			if strings.Contains(hay, t.text) == t.neg {
				continue next
			}
		}
		out = append(out, h)
	}
	return out
}

// matchesTerms は1件が絞り込み条件を満たすかを返す。
// 上限で切る前に1件ずつ判定するため、一覧まとめてではなく1件単位で持つ。
// preResolveTerms は解決前（囲む関数名が分かる前）に掛けてよい条件だけを返す。
// 除外語はパスか行に当たった時点で落として構わない（関数名に当たっても
// 落とすので答えは変わらない）。path: はパスにしか掛からない。肯定の語は
// 関数名にだけ当たる行を落としてしまうので、ここでは掛けない。
func preResolveTerms(terms []refTerm) []refTerm {
	var out []refTerm
	for _, t := range terms {
		if t.neg || t.pathOnly {
			out = append(out, t)
		}
	}
	return out
}

// sureMatchesFirst は、パスと行の字面だけで全条件を満たす行を前に並べる
// （順序はそれぞれの中で保つ）。残りは囲む関数名が分かってから決まる行。
func sureMatchesFirst(hits []DefHit, terms []refTerm) []DefHit {
	if len(terms) == 0 {
		return hits
	}
	sure := hits[:0:0]
	var maybe []DefHit
	for _, h := range hits {
		if len(filterRawRefs([]DefHit{h}, "", "", terms)) == 1 {
			sure = append(sure, h)
		} else {
			maybe = append(maybe, h)
		}
	}
	return append(sure, maybe...)
}

func keepMatchingSites(sites []CallSite, terms []refTerm) []CallSite {
	out := sites[:0:0]
	for _, s := range sites {
		if matchesTerms(s, terms) {
			out = append(out, s)
		}
	}
	return out
}

func matchesTerms(s CallSite, terms []refTerm) bool {
	path := strings.ToLower(filepath.ToSlash(filepath.Clean(s.File)))
	all := path + " " + strings.ToLower(s.Func) + " " + strings.ToLower(s.Text)
	for _, t := range terms {
		hay := all
		if t.pathOnly {
			hay = path
		}
		if strings.Contains(hay, t.text) == t.neg {
			return false
		}
	}
	return true
}

func capSites(sites []CallSite, limit int) ([]CallSite, bool) {
	if len(sites) <= limit {
		return sites, false
	}
	return sites[:limit], true
}

// rgRefSites は索引が使えないときの経路。terms / assignOnly は上限で切る前に
// 掛ける。切ってから絞ると、絞り込みは「先頭 limit 件」の中しか見られない。
// gtags 経路は既にこの順序になっている。
//
// パスでの絞り込みはこれだけでは足りず、rg 自身にも渡す必要がある（下記）。
func rgRefSites(ctx context.Context, word, dir, glob string, limit int, terms []refTerm, assignOnly, readOnly bool, w *Writers, mayOut *MayWrites) ([]CallSite, bool, error) {
	found, err := SearchHits(ctx, Options{
		Pattern: `\b` + regexp.QuoteMeta(word) + `\b`,
		Dir:     dir,
		// path: 条件は rg 自身に渡す。走査してから捨てると、上限に達するまでに
		// 対象へ届かない（linux の ret を path:net/ipv4 で引くと、上限を arch/ と
		// block/ で使い切って net/ に一度も入らず 0 件になった）
		FileGlob:      joinGlobs(glob, pathGlobs(terms)),
		Regex:         true,
		CaseSensitive: true,
		ContextLines:  -1,
		// コメント除外と絞り込みで減るぶんを見込む。絞り込みがあるときは
		// 手前で大きく削られるので、素材を多めに取る。ツリー全体での件数で、
		// 使い切ったら一覧は途中まで（下で truncated を返す）
		MaxResults: rgRefBudget(limit, len(terms) > 0 || assignOnly || readOnly),
		MaxThreads: _defRgThreads,
	})
	if err != nil {
		return nil, false, err
	}
	code := codeOnlyCache{}
	assignRe := assignMatcher(word)
	sites := make([]CallSite, 0, limit)
	for _, m := range found.Matches {
		lines, lerr := CachedLines(m.File)
		if lerr != nil {
			continue
		}
		// コメント・文字列・#if 0 の中だけの出現は参照ではない
		if !code.mentionsInCode(m.File, lines, m.Line, word) {
			continue
		}
		sp, _ := code.containingSpan(m.File, lines, m.Line)
		site := CallSite{
			Func:     sp.Name,
			File:     m.File,
			Line:     sp.Start,
			Table:    sp.Table,
			Grammar:  sp.Grammar,
			CallLine: m.Line,
			Text:     strings.TrimSpace(callSiteText(lines, m.Line)),
		}
		if len(terms) > 0 && !matchesTerms(site, terms) {
			continue
		}
		// 代入の印はここで付ける。上限に達した経路で後からまとめて付けると、
		// 早期 return がそれを飛ばして、打ち切られた一覧だけ印が消える
		codeText := codeLineAt(code, m.File, lines, m.Line, site.Text)
		var may bool
		site.Assign, may = w.lineWrites(codeText, word, assignRe)
		if assignOnly && !site.Assign {
			if may && mayOut != nil {
				mayOut.Total++
				if len(mayOut.Sites) < limit {
					mayOut.Sites = append(mayOut.Sites, site)
				}
			}
			continue
		}
		if readOnly && len(ReadAt(codeText, word, w)) == 0 {
			continue
		}
		if len(sites) >= limit {
			MarkIndirectCalls(sites, word)
			return sites, true, nil
		}
		sites = append(sites, site)
	}
	MarkIndirectCalls(sites, word)
	// 素材の上限で rg を止めたなら、limit に届かなくても全部ではない
	return sites, found.Truncated, nil
}

// pathGlobs は path: / file: の肯定条件を rg の --glob へ写す。
// 否定条件は渡さない（除外は行の字面にも掛かるので、パスだけを見る rg 側へ
// 渡すと意味が変わる）。
func pathGlobs(terms []refTerm) []string {
	var out []string
	for _, t := range terms {
		if t.pathOnly && !t.neg && t.text != "" {
			out = append(out, "**/*"+t.text+"*/**", "**/*"+t.text+"*")
		}
	}
	return out
}

// joinGlobs は既存の glob 指定に条件を足す。区切りは splitGlobs と同じ。
func joinGlobs(glob string, extra []string) string {
	if len(extra) == 0 {
		return glob
	}
	return strings.Join(append(splitGlobs(glob), extra...), ",")
}

// codeLineAt はコメント・文字列を落とした側の行を返す（取れなければ生の行）。
// 代入判定を生の行で行うと、`printf("x = %d")` の書式文字列が代入に見える。
func codeLineAt(code codeOnlyCache, file string, lines []string, line int, raw string) string {
	c := code.get(file, lines)
	if line >= 1 && line <= len(c) {
		return c[line-1]
	}
	return raw
}

// rgRefBudget は rg から読むヒットの数（ツリー全体）。絞り込みがあると手前で大きく
// 削られるので、素材を多めに取る。青天井にすると巨大ツリーで走査自体が終わらない。
// 絞り込みが無くても、コメントの中だけの出現は落ちるので limit より多めに読む。
func rgRefBudget(limit int, filtered bool) int {
	if filtered {
		if n := limit * 60; n < 20000 {
			return n
		}
		return 20000
	}
	return limit * 10
}

// Truncated は上限で切ったか。
func (m *MayWrites) Truncated() bool { return m != nil && m.Total > len(m.Sites) }
