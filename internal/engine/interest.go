package engine

import (
	"regexp"
	"sort"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 呼び出し先のうち「読みに行く価値がある」ものを選ぶ。Follow（関数で、見えていて、
// 汎用品ではない）は辿れるかどうかの印で、長い関数では呼び出し先のほとんどに付く。
// 一覧の * と context の「辿る価値のある呼び出し」はこちらの点数で選ぶ:
//
//   - 外す: ログやエラーの文を組み立てる関数（errmsg、pr_err）、ヘッダーの数行の
//     inline の関数（BufferGetPage のような取り出し）
//   - 上げる: 本体がツリーの .c にある、本体が長い、関数ポインタを通す、条件の下で呼ぶ、
//     呼び出し元の近く

// reNoiseCall はログ・エラーの文を組み立てる関数と、表明の関数の名前。
var reNoiseCall = regexp.MustCompile(`^(?:` +
	`err(?:code|msg|msg_internal|msg_plural|detail|detail_internal|detail_plural|detail_log|hint|hint_plural|context|context_msg|position|internalposition|table|tablecol|tableconstraint|datatype|domainconstraint|finish|start|start_domain|save_start|save_finish|_generic_string)` +
	`|elog_\w+|pre_format_elog_string|format_elog_string|write_stderr|ExceptionalCondition` +
	`|pg_log_\w+|appendStringInfo\w*|psprintf` +
	`|printk\w*|_?printk|pr_\w+|dev_(?:emerg|alert|crit|err|warn|notice|info|dbg)\w*|netdev_(?:err|warn|info|dbg)\w*` +
	`|WARN\w*|BUG\w*|trace_\w+|__warn_printk` +
	`|v?f?printf|v?s?n?printf|fputs|puts|perror|syslog|assert|__assert_fail` +
	`)$`)

// smallBodyLines 以下の本体の関数は、取り出しや判定の類とみる（ヘッダーの inline でも
// .c でも。中で何かを呼んでいても、読みに行くより呼んでいる行を読む方が早い）。
const smallBodyLines = 10

// rankCallees は呼び出し先（下の段も）に点数と * の印を付ける。
func (e *Engine) rankCallees(cs []Callee, callerRel string) {
	sizes := map[string][]search.FuncRange{}
	for i := range cs {
		c := &cs[i]
		c.Interest, c.Worth = e.calleeInterest(*c, callerRel, sizes)
		if len(c.Children) > 0 && c.Def != nil {
			e.rankCallees(c.Children, c.Def.File)
		}
	}
}

// calleeInterest は呼び出し先 1 件の点数と、読みに行く価値があるか。
func (e *Engine) calleeInterest(c Callee, callerRel string, sizes map[string][]search.FuncRange) (int, bool) {
	if !c.Follow || reNoiseCall.MatchString(c.Name) {
		return 0, false
	}
	score := 10
	body := 0
	inHeader := false
	if c.Def != nil && c.Kind == "func" {
		inHeader = isHeader(c.Def.File)
		abs := e.Abs(c.Def.File)
		frs, ok := sizes[abs]
		if !ok {
			frs = search.CachedFunctionRanges(abs)
			sizes[abs] = frs
		}
		for _, fr := range frs {
			if !fr.Table && fr.Start <= c.Def.Line && c.Def.Line <= fr.End {
				body = fr.End - c.Def.Line + 1
			}
		}
		if body > 0 && body <= smallBodyLines {
			return 1, false // 数行の関数（取り出し・判定）
		}
		if !inHeader {
			score += 3
		}
		switch {
		case body >= 40:
			score += 3
		case body >= 15:
			score += 2
		}
	}
	if c.Via != "" || c.Kind == "param" || c.Kind == "local" {
		score += 3
	}
	if len(c.When) > 0 {
		score++
	}
	if c.Near || (c.Def != nil && inCallerSubtree(c.Def.File, callerRel)) {
		score++
	}
	if c.Confidence == "low" {
		score -= 2
	}
	return score, true
}

// rankedCallees は * の付いた呼び出し先を点数の順に（同じ点なら行の順に）、名前ごとに
// 1 件にして返す。2 つ目は、名前でまとめた後に印の付かなかった呼び出し先の名前の数。
func rankedCallees(cs []Callee) (worth []Callee, plain int) {
	seen := map[string]bool{}
	plainSeen := map[string]bool{}
	for _, c := range cs {
		if !c.Worth {
			if !plainSeen[c.Name] {
				plainSeen[c.Name] = true
			}
			continue
		}
		if seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		worth = append(worth, c)
	}
	for n := range plainSeen {
		if !seen[n] {
			plain++
		}
	}
	sort.SliceStable(worth, func(i, j int) bool {
		if worth[i].Interest != worth[j].Interest {
			return worth[i].Interest > worth[j].Interest
		}
		return worth[i].CallLine < worth[j].CallLine
	})
	return worth, plain
}
