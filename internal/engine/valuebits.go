package engine

import (
	"math/bits"
	"sort"
	"strconv"
	"strings"
)

// ---- value --bits: フラグの値を、ビットの定数の和として読む ----

// BitsAnswer は値をビットの定数で組み立てた答え。
type BitsAnswer struct {
	// Family は組み立てに使った定数の仲間（enum か #define の名前の頭）
	Family string `json:"family,omitempty"`
	// Parts は値のビットを 1 つずつ持つ定数（ビットの低い順）。同じ値の別名は Aliases に
	Parts []BitPart `json:"parts"`
	// Masks は値に収まる、2 ビット以上の定数（O_ACCMODE のような組や範囲）。Parts と
	// 重なるので、どちらで読むかは読み手が決める
	Masks []ValueHit `json:"masks,omitempty"`
	// Remainder は Parts で埋まらなかったビット（16 進。全部埋まれば空）
	Remainder string `json:"remainder,omitempty"`
	// Others はほかの仲間で組み立てた答えの短い形（"enum x: A|B, rest 0x400"）
	Others []string `json:"others,omitempty"`
}

// BitPart は 1 ビットの定数。
type BitPart struct {
	ValueHit
	Aliases []string `json:"aliases,omitempty"`
}

// decomposeBits は値 n のビットに収まる定数（cands と、その値 vals）から、1 ビットの
// 定数で n を組み立てる。仲間（Family）ごとに組み立て、一番多くのビットを埋めた仲間を
// 答えにする（同じなら名前の少ない方、次に名前の順）。仲間の分からない定数の寄せ集めは、
// ほかに仲間が無いときだけ答えにする。
func decomposeBits(n int64, cands []ValueHit, vals []int64) *BitsAnswer {
	type fam struct {
		name   string
		single map[int64][]ValueHit // 1 ビットの値 → 定数
		masks  []ValueHit
		cover  int64
	}
	fams := map[string]*fam{}
	var order []string
	for i, h := range cands {
		f := fams[h.Family]
		if f == nil {
			f = &fam{name: h.Family, single: map[int64][]ValueHit{}}
			fams[h.Family] = f
			order = append(order, h.Family)
		}
		v := vals[i]
		if bits.OnesCount64(uint64(v)) == 1 {
			f.single[v] = append(f.single[v], h)
			f.cover |= v
		} else {
			f.masks = append(f.masks, h)
		}
	}
	sort.Strings(order)
	sort.SliceStable(order, func(i, j int) bool {
		a, b := fams[order[i]], fams[order[j]]
		// 仲間の分からない定数（名前の頭が共通でない #define）は、ほかに仲間が無いときだけ
		if (a.name == "") != (b.name == "") {
			return b.name == ""
		}
		ca, cb := bits.OnesCount64(uint64(a.cover)), bits.OnesCount64(uint64(b.cover))
		if ca != cb {
			return ca > cb
		}
		return len(a.single) < len(b.single)
	})
	ans := &BitsAnswer{Parts: []BitPart{}}
	build := func(f *fam) ([]BitPart, int64) {
		var parts []BitPart
		for b := 0; b < 63; b++ {
			v := int64(1) << b
			hs := f.single[v]
			if len(hs) == 0 {
				continue
			}
			sort.Slice(hs, func(i, j int) bool { return hs[i].Name < hs[j].Name })
			p := BitPart{ValueHit: hs[0]}
			for _, h := range hs[1:] {
				if h.Name != p.Name {
					p.Aliases = append(p.Aliases, h.Name)
				}
			}
			parts = append(parts, p)
		}
		return parts, n &^ f.cover
	}
	for i, name := range order {
		f := fams[name]
		parts, rest := build(f)
		if i == 0 {
			ans.Family, ans.Parts, ans.Masks = name, parts, f.masks
			if ans.Parts == nil {
				ans.Parts = []BitPart{}
			}
			if rest != 0 {
				ans.Remainder = "0x" + strconv.FormatInt(rest, 16)
			}
			sort.Slice(ans.Masks, func(a, b int) bool { return ans.Masks[a].Name < ans.Masks[b].Name })
			continue
		}
		if len(parts) == 0 || len(ans.Others) >= 5 {
			continue
		}
		var names []string
		for _, p := range parts {
			names = append(names, p.Name)
		}
		label := name
		if label == "" {
			label = "(no common prefix)"
		}
		s := label + ": " + strings.Join(names, "|")
		if rest != 0 {
			s += ", rest 0x" + strconv.FormatInt(rest, 16)
		}
		ans.Others = append(ans.Others, s)
	}
	if ans.Family == "" && len(order) == 0 {
		ans.Remainder = "0x" + strconv.FormatInt(n, 16)
	}
	return ans
}
