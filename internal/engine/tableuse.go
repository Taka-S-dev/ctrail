package engine

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 表（関数ポインタを入れた struct の変数・配列）を名前で使う所のうち、impact で辿るのは
// 関数が入っているメンバーを通す使用だけ。`smgrsw[i].smgr_exists(...)` は表を使っているが、
// mdreadv の入っている .smgr_readv は呼ばない。

// hold は表 table（file の line 行）の slot に関数が入っていることを控える。
func (w *tableWalk) hold(table, file string, line int, slot Slot) {
	k := table + "@" + file
	if w.held[k] == nil {
		w.held[k] = map[string]bool{}
		w.notes[k] = &TableNote{Table: table, File: file, Line: line}
		w.order = append(w.order, k)
	}
	if !w.held[k][slot.Member] {
		w.held[k][slot.Member] = true
		w.notes[k].Members = append(w.notes[k].Members, slot.Struct+"."+slot.Member)
	}
}

// tableNotes は控えた表ごとの、辿らなかったものの一覧（見つけた順）。何も外して
// いない表は出さない。
func (w *tableWalk) tableNotes() []TableNote {
	var out []TableNote
	for _, k := range w.order {
		n := w.notes[k]
		if n.OtherMembers > 0 || n.Other > 0 || len(n.NoCalls) > 0 {
			out = append(out, *n)
		}
	}
	return out
}

// fromTableUses は表 t を名前で使う所から、関数に届きうるものだけを段にする。
//
// 関数が入っているメンバーが分かっている表なら、そのメンバーを通す使用
// （`smgrsw[i].smgr_readv(...)`）だけを残す。別のメンバーを通す使用は関数に届かず、
// 名前だけの使用（`&def_blk_fops` を比べる・入れる、要素数、渡す）は呼び出しではないので、
// どちらも辿らずに数える。名前だけの使用から先でメンバーを通して呼ぶ所は、メンバーの型の
// 検索（memberCallSites）が拾う。メンバーが分からない表（関数ポインタの配列など）は、
// 今までどおり使用を全部辿る。
func (w *tableWalk) fromTableUses(t ImpactFunc, sites []search.CallSite) []ImpactFunc {
	k := t.Func + "@" + t.File
	held := w.held[k]
	if len(held) == 0 {
		return w.fromSites(t.Func, sites, true)
	}
	note := w.notes[k]
	var out []ImpactFunc
	for _, s := range sites {
		if s.Func == "" || s.Table {
			out = append(out, w.fromSites(t.Func, []search.CallSite{s}, true)...)
			continue
		}
		how, other := "", false
		for _, u := range tableMemberUses(w.e.codeLine(s.File, s.CallLine, s.Text), t.Func) {
			switch {
			case u.member == "" && u.call:
				// 関数ポインタの配列の要素を呼ぶ（`T[i](...)`）
				how = "calls an element of"
			case u.member != "" && held[u.member]:
				how = "uses ->" + u.member + " of"
				if u.call {
					how = "calls ->" + u.member + " of"
				}
			case u.member != "":
				other = true
			}
			if how != "" {
				break
			}
		}
		switch {
		case how != "":
			for _, g := range w.fromSites(t.Func, []search.CallSite{s}, true) {
				g.How = how
				out = append(out, g)
			}
		case other:
			note.OtherMembers++
		default:
			note.Other++
			if len(note.OtherAt) < 10 {
				note.OtherAt = append(note.OtherAt, w.e.Rel(s.File)+":"+strconv.Itoa(s.CallLine)+"  "+strings.TrimSpace(s.Text))
			}
		}
	}
	return out
}

// tableUse は行の中の表の名前の 1 か所: 添字の後ろのメンバー（無ければ空）と、それを
// 呼んでいるか。
type tableUse struct {
	member string
	call   bool
}

// tableMemberUses は line（コメントと文字列を落とした行）の中の table の使用を、
// `T[...][...].m(`・`T->m`・`T[i](` の形で読む。
func tableMemberUses(line, table string) []tableUse {
	var out []tableUse
	skip := func(i int) int {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		return i
	}
	for from := 0; ; {
		i := strings.Index(line[from:], table)
		if i < 0 {
			break
		}
		i += from
		from = i + len(table)
		if i > 0 && isIdentByte(line[i-1]) || from < len(line) && isIdentByte(line[from]) {
			continue
		}
		j := skip(from)
		subscripted := false
		for j < len(line) && line[j] == '[' {
			subscripted = true
			depth := 0
			for ; j < len(line); j++ {
				if line[j] == '[' {
					depth++
				} else if line[j] == ']' {
					depth--
					if depth == 0 {
						j++
						break
					}
				}
			}
			j = skip(j)
		}
		u := tableUse{}
		switch {
		case strings.HasPrefix(line[j:], "->"):
			j += 2
		case strings.HasPrefix(line[j:], ".") && !strings.HasPrefix(line[j:], "..."):
			j++
		default:
			u.call = subscripted && j < len(line) && line[j] == '('
			out = append(out, u)
			continue
		}
		j = skip(j)
		e := j
		for e < len(line) && isIdentByte(line[e]) {
			e++
		}
		u.member = line[j:e]
		u.call = skip(e) < len(line) && line[skip(e)] == '('
		out = append(out, u)
	}
	return out
}

// keepTableCalls は callers で、表 table を名前で使う行のうち、関数の入っているメンバー
// member に届きうるものだけを残す（impact の fromTableUses と同じ決まり）。
//
// その関数の中で member を通して呼ぶなら残して上へ辿る。表を名前だけで使う（返す、比べる、
// 大きさを見る）なら行は残すが上へは辿らない（関数に渡す所は辿る）。別のメンバーを通す使用しか無い関数は
// mdreadv に届かないので外し、数える。関数の外の行と表の行は今までどおり。
func (e *Engine) keepTableCalls(nodes []CallerNode, table, member string, res *CallersResult) []CallerNode {
	kept := nodes[:0]
	cut := 0
	for _, n := range nodes {
		if n.Func == "" || n.Table || n.Grammar || n.Define != "" {
			kept = append(kept, n)
			continue
		}
		abs := e.Abs(n.File)
		lines := []int{n.CallLine}
		for _, mc := range n.MoreCalls {
			lines = append(lines, mc.CallLine)
		}
		held, other, plain := false, false, false
		for _, l := range lines {
			for _, u := range tableMemberUses(e.codeLine(abs, l, n.Text), table) {
				switch {
				case u.member == member:
					held = true
				case u.member != "":
					other = true
				default:
					plain = true
				}
			}
		}
		switch {
		case held || !plain && !other || callsMember(abs, n.CallLine, member):
			// 行から使い方が読めないもの（マクロの中）も、今までどおり辿る
			kept = append(kept, n)
		case plain:
			// 登録の関数に渡す所は、誰が登録するかを見せるので辿る（呼び出しの道は、メンバーの
			// 型での検索が拾う）。返す・比べる・大きさを見るだけの所は辿らない
			if _, _, ok := passedAt(n.Text, table); !ok {
				_, _, ok = passedAt(callTextAround(abs, n.CallLine), table)
				n.tableUse = !ok
			}
			kept = append(kept, n)
		default:
			cut++
		}
	}
	if cut > 0 {
		res.TableOther += cut
		if !slices.Contains(res.TableOtherIn, table) {
			res.TableOtherIn = append(res.TableOtherIn, table)
		}
	}
	return kept
}

// dropSameFuncs は rows のうち、have に同じ関数（ファイルと名前）の行があるものを落とす。
func dropSameFuncs(rows, have []CallerNode) []CallerNode {
	if len(have) == 0 {
		return rows
	}
	seen := map[string]bool{}
	for _, h := range have {
		seen[h.Func+"@"+h.File] = true
	}
	out := rows[:0:0]
	for _, r := range rows {
		if r.Func != "" && seen[r.Func+"@"+r.File] {
			continue
		}
		out = append(out, r)
	}
	return out
}
