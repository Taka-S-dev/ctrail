package engine

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// context の長い本体から残す行と、並べる呼び出し先の選び方。

// contextCallees は context に並べる呼び出し先を選ぶ: 読みに行く価値のあるもの（*）を
// 点数の順に、名前ごとに 1 件。足りなければ、ほかの辿れる呼び出し先（短い関数など。
// ログ・エラーの文の組み立ては除く）で埋める。2 つ目は並べなかった、辿れる呼び出し先の
// 名前の数。
func contextCallees(cs []Callee) ([]Callee, int) {
	worth, _ := rankedCallees(cs)
	out := worth
	if len(out) > contextMaxCallees {
		out = out[:contextMaxCallees]
	}
	listed := map[string]bool{}
	for _, c := range out {
		listed[c.Name] = true
	}
	if len(out) < contextMaxCallees {
		var fill []Callee
		for _, c := range cs {
			if c.Follow && !c.Worth && c.Interest > 0 && !listed[c.Name] {
				listed[c.Name] = true
				fill = append(fill, c)
			}
		}
		sort.SliceStable(fill, func(i, j int) bool { return fill[i].Interest > fill[j].Interest })
		for _, c := range fill {
			if len(out) == contextMaxCallees {
				break
			}
			out = append(out, c)
		}
	}
	listed = map[string]bool{}
	for _, c := range out {
		listed[c.Name] = true
	}
	omitted := map[string]bool{}
	for _, c := range cs {
		// 汎用品・マクロ・見えない定義は callees でも辿らない物なので、数えない
		if c.Follow && !listed[c.Name] {
			omitted[c.Name] = true
		}
	}
	return out, len(omitted)
}

// contextOmitReason は呼び出し先を並べきらなかった理由の文。
func contextOmitReason(name string, shown, omitted int) string {
	return "listed " + strconv.Itoa(shown) + " called function(s) ranked by interest; " + strconv.Itoa(omitted) +
		" more not listed (logging and error-message helpers, short helpers, or below the cut); `callees " + name + "` lists them all"
}

// 要の行の種類と優先度（小さいほど先に残す）。
const (
	keepHead = iota
	keepCore // クリティカルセクション・ロック・WAL・エラー・goto とラベル
	keepRet  // return と、関数ポインタを通す呼び出し
	keepCall // 読みに行く価値のある呼び出し
	keepPlain
)

var (
	reKeepCrit  = regexp.MustCompile(`\b(?:START_CRIT_SECTION|END_CRIT_SECTION|HOLD_INTERRUPTS|RESUME_INTERRUPTS|local_irq_\w+|local_bh_\w+|preempt_(?:disable|enable)\w*|rcu_read_(?:lock|unlock)\w*|PG_TRY|PG_CATCH|PG_FINALLY|PG_END_TRY|PG_RE_THROW)\b`)
	reKeepError = regexp.MustCompile(`\b(?:ereport|elog|ereturn|errsave|BUG_ON|BUG|WARN_ON\w*|WARN|panic|abort|pr_err|pr_crit|pr_emerg|pr_alert|dev_err|dev_crit|ext4_error\w*|ext4_warning\w*)\s*\(`)
	reKeepGoto  = regexp.MustCompile(`^\s*goto\s+\w+\s*;`)
	reKeepLabel = regexp.MustCompile(`^\s*([A-Za-z_]\w*)\s*:\s*(?:/[/*].*)?$`)
	reKeepRet   = regexp.MustCompile(`^\s*return\b`)
	reCallNames = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*\(`)
)

// keyCallName は、名前がロック・WAL・ジャーナルの呼び出しらしいか。
// snake_case の区切り（spin_lock、log_heap_new_cid）か CamelCase の語（LockBuffer、
// XLogInsert）で見る。`BufferGetBlockNumber` の Block は Lock ではない。
func keyCallName(name string) bool {
	for _, w := range nameWords(name) {
		switch w {
		case "lock", "unlock", "trylock", "locked", "lwlock", "spinlock", "mutex", "sem",
			"xlog", "wal", "journal", "jbd2", "log", "lsn", "fsync", "sync", "flush", "barrier":
			return true
		}
	}
	return false
}

// nameWords は名前を _ と大文字の境目で小文字の語に分ける（XLogInsert → xlog insert,
// LWLockAcquire → lwlock acquire）。大文字の続きは 1 語にまとめ、続く小文字の語の頭は
// 次の語に渡す。ただし 2 文字の大文字の続き（XL、LW）は次の語とつなぐ。
func nameWords(name string) []string {
	var out []string
	for _, part := range strings.Split(name, "_") {
		if part == "" {
			continue
		}
		rs := []rune(part)
		start := 0
		for i := 1; i < len(rs); i++ {
			if unicode.IsUpper(rs[i]) && unicode.IsLower(rs[i-1]) {
				out = append(out, strings.ToLower(string(rs[start:i])))
				start = i
			}
		}
		out = append(out, strings.ToLower(string(rs[start:])))
	}
	return out
}

// bodyKeep は長い本体（start〜end 行）から見せる行を選ぶ。head は定義の行（前のコメントは
// 本体の範囲に入るが、頭として残すのはシグネチャから）。calls は読みに行く価値のある
// 呼び出しと関数ポインタの呼び出しの行、others はほかの辿れる呼び出しの行（余りで残す）。
// 関数全体から要の行を選び、上限を超えれば優先度の低いものから落とす（行の順に削ると、
// 長い関数の後ろ半分が消える）。
func bodyKeep(lines []string, start, end, head int, calls, others []int) map[int]bool {
	if end > len(lines) {
		end = len(lines)
	}
	code := search.CodeLines(lines[start-1 : end])
	at := func(n int) string { return code[n-start] }
	prio := map[int]int{}
	mark := func(n, p int) {
		if n < start || n > end {
			return
		}
		if q, ok := prio[n]; !ok || p < q {
			prio[n] = p
		}
	}
	if head < start || head > end {
		head = start
	}
	for i := head; i < head+contextHeadLines && i <= end; i++ {
		mark(i, keepHead)
	}
	mark(end, keepHead)
	for n := start; n <= end; n++ {
		t := at(n)
		if strings.TrimSpace(t) == "" {
			continue
		}
		switch {
		case reKeepCrit.MatchString(t), reKeepError.MatchString(t), reKeepGoto.MatchString(t):
			mark(n, keepCore)
		case reKeepLabel.MatchString(t) && !isCaseLabel(t):
			mark(n, keepCore)
		case reKeepRet.MatchString(t):
			mark(n, keepRet)
		}
		for _, m := range reCallNames.FindAllStringSubmatch(t, -1) {
			if keyCallName(m[1]) {
				mark(n, keepCore)
			}
		}
	}
	for _, n := range calls {
		mark(n, keepCall)
	}
	for _, n := range others {
		mark(n, keepPlain)
	}
	order := make([]int, 0, len(prio))
	for n := range prio {
		order = append(order, n)
	}
	sort.Slice(order, func(i, j int) bool {
		if prio[order[i]] != prio[order[j]] {
			return prio[order[i]] < prio[order[j]]
		}
		return order[i] < order[j]
	})
	keep := map[int]bool{}
	for _, n := range order {
		if len(keep) == contextKeepLines {
			break
		}
		keep[n] = true
	}
	// 残りで、要の行（頭とロック・WAL・エラーなど）の次の行（続きの引数や中身）を足す
	for _, n := range order {
		if prio[n] > keepCore || !keep[n] {
			continue
		}
		if m := n + 1; m <= end && !keep[m] && len(keep) < contextKeepLines+contextKeepLines/4 {
			keep[m] = true
		}
	}
	// 1〜2 行だけの隙間は、省いた印より行そのものの方が短い
	for n := start; n <= end; n++ {
		if keep[n] {
			continue
		}
		j := n
		for j <= end && !keep[j] {
			j++
		}
		if j-n <= 2 && n > start && j <= end {
			for k := n; k < j; k++ {
				keep[k] = true
			}
		}
		n = j
	}
	return keep
}

// isCaseLabel は `default:` や `case X:` のような switch の印か。
func isCaseLabel(t string) bool {
	m := reKeepLabel.FindStringSubmatch(t)
	return m != nil && (m[1] == "default" || m[1] == "public" || m[1] == "private" || m[1] == "protected")
}
