package engine

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// refs --receiver: メンバーの参照のうち、受け手の式（`MyProc->lwWaiting` の MyProc）が
// 指定に合うものだけを残す。型で絞る（--type）と、同じ型の別の変数（`waiter->lwWaiting`）も
// 残るので、「この変数を通した使用だけ」を見たいときに使う。比べるのは書かれた式の文字
// そのもの（空白を落とし、`.` と `->` は区別しない）。末尾の `*` は前方一致。
// 埋め込みのメンバーを `.` や `[i]` で辿った使用（`MyProc->vxid.lxid` の受け手 MyProc->vxid）は、
// 同じ物の中なので MyProc にも合う。`->` で別の物へ移った使用（`MyProc->next->x`）は合わない。

// normReceiver は受け手の式を比べる形にする（空白を落とし、`->` を `.` にし、
// 全体を包む括弧と先頭の & と * を外す。`(*p).x` は `p->x` と同じ）。
func normReceiver(s string) string {
	s = strings.Join(strings.Fields(s), "")
	s = strings.ReplaceAll(s, "->", ".")
	for {
		t := strings.TrimLeft(s, "&*")
		if strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")") && unwrapParens(t) != t {
			t = unwrapParens(t)
		}
		if t == s {
			return s
		}
		s = t
	}
}

// receiverMatcher は --receiver の指定。
type receiverMatcher struct {
	want   string
	prefix bool
}

func newReceiverMatcher(expr string) receiverMatcher {
	expr = strings.TrimSpace(expr)
	m := receiverMatcher{}
	if strings.HasSuffix(expr, "*") {
		m.prefix = true
		expr = strings.TrimSuffix(expr, "*")
	}
	m.want = normReceiver(expr)
	return m
}

// recvUse はメンバーの使用 1 つの受け手の式と、メンバーへの演算子が `->` か。
type recvUse struct {
	expr  string
	arrow bool
}

func (m receiverMatcher) match(u recvUse) bool {
	r := normReceiver(u.expr)
	if m.prefix {
		return strings.HasPrefix(r, m.want)
	}
	if r == m.want {
		return true
	}
	if u.arrow {
		return false // `W->next->x` の x は W の指す物の中ではない
	}
	raw := strings.Join(strings.Fields(u.expr), "")
	for _, cut := range embeddedCuts(raw) {
		if normReceiver(raw[:cut]) == m.want {
			return true
		}
	}
	return false
}

// embeddedCuts は、`.` でメンバーを読む受け手の式 r（空白を落としたもの）を、同じ物の中に
// 留まる所で後ろから切る位置を返す。`a->b.c[i]` なら `a->b.c`、`a->b`、`a` の位置。`.` と
// `[` は埋め込みなので続けて切れる。`->` は 1 回だけ（その左の式が指す物の中）で止める。
// 括弧の中（`get(x.y)`、`a[p->i]`）は見ない。
func embeddedCuts(r string) []int {
	var cuts []int
	depth := 0
	for i := len(r) - 1; i > 0; i-- {
		switch c := r[i]; {
		case c == ')' || c == ']':
			depth++
		case c == '(':
			depth--
		case c == '[':
			depth--
			if depth == 0 {
				cuts = append(cuts, i)
			}
		case depth != 0:
		case c == '>' && r[i-1] == '-':
			return append(cuts, i-1)
		case c == '.':
			cuts = append(cuts, i)
		}
	}
	return cuts
}

// receiversOf は code の行で member をメンバーとして使っている所の、受け手の式を全部返す
// （`a->b[i].c->member` なら `a->b[i].c`）。
func receiversOf(code, member string) []recvUse {
	re := regexp.MustCompile(`(->|\.)\s*` + regexp.QuoteMeta(member) + `\b`)
	var out []recvUse
	for _, loc := range re.FindAllStringIndex(code, -1) {
		if r := receiverBefore(code, loc[0]); r != "" {
			out = append(out, recvUse{expr: r, arrow: code[loc[0]] == '-'})
		}
	}
	return out
}

// receiversFor は receiversOf の、mode の出現（書き込み・読み出し）だけに絞った形。
// `proc->x = MyProc->x;` を --assign で見るなら、受け手は左の proc だけ。mode の出現が
// 見つからない行（複数行にまたがる式）は、行のすべての出現で見る（落とすより残す）。
func receiversFor(code, member string, mode useMode, w *search.Writers) []recvUse {
	if mode == useAny {
		return receiversOf(code, member)
	}
	pos := usePositions(code, member, mode, w)
	if len(pos) == 0 {
		return receiversOf(code, member)
	}
	var out []recvUse
	for _, p := range pos {
		before := strings.TrimRight(code[:p], " \t")
		end, arrow := -1, false
		switch {
		case strings.HasSuffix(before, "->"):
			end, arrow = len(before)-2, true
		case strings.HasSuffix(before, "."):
			end = len(before) - 1
		}
		if end < 0 {
			continue // 裸の名前（ローカル・グローバル）の出現
		}
		if r := receiverBefore(code, end); r != "" {
			out = append(out, recvUse{expr: r, arrow: arrow})
		}
	}
	return out
}

// receiverBefore は code の end の手前にある、メンバーの受け手の式を返す。名前、`->`、`.`、
// 対になった [] と () を後ろから読む（`(*p)`、`arr[i]`、`get(x)->`）。
func receiverBefore(code string, end int) string {
	skip := func(i int) int {
		for i > 0 && (code[i-1] == ' ' || code[i-1] == '\t') {
			i--
		}
		return i
	}
	i := skip(end)
	for i > 0 {
		c := code[i-1]
		switch {
		case c == ']' || c == ')':
			open := byte('[')
			if c == ')' {
				open = '('
			}
			depth, j := 0, i-1
			for ; j >= 0; j-- {
				if code[j] == c {
					depth++
				} else if code[j] == open {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if j < 0 {
				return strings.TrimSpace(code[i:end])
			}
			i = j
			// 括弧のすぐ前の名前（`arr[i]` の arr、`get(x)` の get）も式の一部
			if i > 0 && isIdentByte(code[i-1]) {
				continue
			}
		case isIdentByte(c):
			k := i
			for k > 0 && isIdentByte(code[k-1]) {
				k--
			}
			if cKeyword[code[k:i]] {
				return strings.TrimSpace(code[i:end])
			}
			i = k
		default:
			return strings.TrimSpace(code[i:end])
		}
		// 前に `->` か `.` が続いていれば、その前も受け手
		k := skip(i)
		switch {
		case k >= 2 && code[k-2:k] == "->":
			i = skip(k - 2)
		case k >= 1 && code[k-1] == '.':
			i = skip(k - 1)
		default:
			return strings.TrimSpace(code[i:end])
		}
	}
	return strings.TrimSpace(code[i:end])
}

// keepReceiver は refs のうち、member の受け手が m に合う行だけを残す。mode が書き込み・
// 読み出しなら、その出現の受け手で決める（行のどこかに受け手があるだけでは残さない）。
func (e *Engine) keepReceiver(refs []search.Reference, member string, m receiverMatcher, mode useMode) []search.Reference {
	out := refs[:0:0]
	w := search.WritersFor(e.Root)
	for _, r := range refs {
		code := e.codeLine(r.File, r.Line, r.Text)
		for _, recv := range receiversFor(code, member, mode, w) {
			if m.match(recv) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// filteredOutNoteScan は、絞り込みで全部が外れたときに見直す参照の数の上限。
const filteredOutNoteScan = 500

// filteredOutNote は --receiver / --type で参照が 1 つも残らなかったとき、絞る前に何が
// あったか（件数と、見えた受け手の式や持ち主の型の上位）と、次に打つ問い合わせを言う。
// 「参照が無い」と「指定に合う参照が無い」を取り違えないため。
func (e *Engine) filteredOutNote(o RefOptions, owner string, mode useMode, pre []search.Reference) string {
	total, checked := len(pre), ""
	if len(pre) > filteredOutNoteScan {
		pre = pre[:filteredOutNoteScan]
		checked = " (in the first " + strconv.Itoa(filteredOutNoteScan) + ")"
	}
	what, flag := "reference(s)", ""
	switch mode {
	case useWrite:
		what, flag = "write(s)", " --assign"
	case useRead:
		what, flag = "read(s)", " --read"
	}
	n := strconv.Itoa(total)
	counts := map[string]int{}
	if o.Receiver != "" {
		m := newReceiverMatcher(o.Receiver)
		kept := e.keepReceiver(pre, o.Word, m, mode)
		if len(kept) == 0 {
			w := search.WritersFor(e.Root)
			for _, r := range pre {
				for _, u := range receiversFor(e.codeLine(r.File, r.Line, r.Text), o.Word, mode, w) {
					counts[strings.Join(strings.Fields(u.expr), "")]++
				}
			}
			s := n + " " + what + " of " + o.Word + ", none through " + o.Receiver
			if top := topCounts(counts, 3); len(top) > 0 {
				s += "; receivers seen" + checked + ": " + strings.Join(top, ", ") + "; e.g. `refs " + o.Word + flag + " --receiver '" + firstKey(top) + "'`"
			}
			return s
		}
		pre = kept
		n = strconv.Itoa(len(pre))
	}
	if owner == "" {
		return ""
	}
	for _, r := range pre {
		code := e.codeLine(r.File, r.Line, r.Text)
		owners, _, ok := e.writtenOwners(r.File, r.Line, code, o.Word, mode)
		if !ok {
			if ow, isMember := e.memberOwnerAt(r.File, r.Line, code, o.Word); isMember {
				owners = []string{ow}
			}
		}
		for _, ow := range owners {
			if ow == "" {
				continue
			}
			if isAnonStruct(ow) {
				if p, ok := search.AnonStructPath(e.Root, ow); ok {
					ow = p
				}
			}
			counts[ow]++
		}
	}
	s := n + " " + what + " of " + o.Word + ", none as a member of " + o.Type
	if top := topCounts(counts, 3); len(top) > 0 {
		s += "; member uses seen" + checked + " in: " + strings.Join(top, ", ") + "; e.g. `refs " + o.Word + flag + " --type " + firstKey(top) + "`"
	}
	return s
}

// topCounts は数の多い順に上位 k 件を「名前 (数)」の形で返す。
func topCounts(counts map[string]int, k int) []string {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if counts[keys[i]] != counts[keys[j]] {
			return counts[keys[i]] > counts[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if len(keys) > k {
		keys = keys[:k]
	}
	out := make([]string, len(keys))
	for i, key := range keys {
		out[i] = key + " (" + strconv.Itoa(counts[key]) + ")"
	}
	return out
}

// firstKey は topCounts の先頭の名前（数を外したもの）。
func firstKey(top []string) string {
	if i := strings.LastIndex(top[0], " ("); i >= 0 {
		return top[0][:i]
	}
	return top[0]
}
