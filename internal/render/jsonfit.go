package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// JSONCutKey は、上限に収めるために一覧を切った JSON のオブジェクトに足す欄の名前。
// 中身は {"max_chars": N, "omitted": {"一覧の道": 落とした数}}。
const JSONCutKey = "output_cut"

// MarshalJSON は v を JSON にする（< > & を < などに逃がさない: C の -> が読めなくなる）。
// indent なら 2 文字ずつ字下げする。
func MarshalJSON(v any, indent bool) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// FitJSON は v を max 文字（0 以下なら切らない）に収めた JSON にする。読める JSON のまま
// にするため、文字の途中では切らず、一覧（オブジェクトの並び）の後ろから要素を落とす。
// 深い一覧（呼び出し元の木の下の段、ヒットの前後の行）から先に落とし、浅い一覧の頭
// （近い答え）を残す。落としたら、答えがオブジェクトなら JSONCutKey の欄に一覧ごとの
// 落とした数を書く。note は切ったことを言う 1 行（切らなければ空）: 答えが配列で欄を
// 足せないとき、呼ぶ側はこれを別に（stderr や別の段落で）伝える。
func FitJSON(v any, max int, indent bool) (out []byte, note string, err error) {
	compact, err := MarshalJSON(v, false)
	if err != nil {
		return nil, "", err
	}
	size := func(b []byte) int { return utf8.RuneCount(b) }
	full := compact
	if indent {
		if full, err = MarshalJSON(v, true); err != nil {
			return nil, "", err
		}
	}
	if max <= 0 || size(full) <= max {
		return full, "", nil
	}
	root, err := parseJNode(compact)
	if err != nil {
		// 読み直せないことはないはずだが、そのときは切らずに返す（壊れた JSON は出さない）
		return full, "", nil
	}
	// 字下げの分は、切った後の字下げした長さで確かめ、超えた分だけ予算を下げてやり直す
	budget := max - 160
	var best []byte
	var omitted map[string]int
	for try := 0; try < 4 && budget > 0; try++ {
		r := root.clone()
		omitted = map[string]int{}
		r.shrink(budget, omitted)
		if r.kind == '{' && len(omitted) > 0 {
			r.addCut(max, omitted)
		}
		b := r.encode()
		if indent {
			var ib bytes.Buffer
			if json.Indent(&ib, b, "", "  ") == nil {
				b = append(ib.Bytes(), '\n')
			}
		} else {
			b = append(b, '\n')
		}
		best = b
		if size(b) <= max {
			break
		}
		budget -= size(b) - max + 40
	}
	total := 0
	for _, n := range omitted {
		total += n
	}
	note = fmt.Sprintf("JSON cut at %d characters: %d list item(s) left out (%s)", max, total, omittedText(omitted))
	if size(best) > max {
		note = fmt.Sprintf("JSON could not be cut to %d characters without breaking it (%d characters); narrow the question", max, size(best))
	}
	return best, note, nil
}

func omittedText(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+": "+strconv.Itoa(m[k]))
	}
	return strings.Join(parts, ", ")
}

// jnode は順序を保った JSON の木（encoding/json の map では欄の順が変わる）。
type jnode struct {
	kind  byte // '{' '[' または 0（値そのもの）
	raw   []byte
	keys  []string
	vals  []*jnode
	elems []*jnode
	size  int // 書いたときの文字数（encode で数え直す）
}

func parseJNode(b []byte) (*jnode, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	n, err := readJNode(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing data")
	}
	return n, nil
}

func readJNode(dec *json.Decoder) (*jnode, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch d := t.(type) {
	case json.Delim:
		switch d {
		case '{':
			n := &jnode{kind: '{'}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, _ := kt.(string)
				v, err := readJNode(dec)
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, k)
				n.vals = append(n.vals, v)
			}
			_, err := dec.Token()
			return n, err
		case '[':
			n := &jnode{kind: '['}
			for dec.More() {
				v, err := readJNode(dec)
				if err != nil {
					return nil, err
				}
				n.elems = append(n.elems, v)
			}
			_, err := dec.Token()
			return n, err
		}
		return nil, fmt.Errorf("unexpected %v", d)
	default:
		raw, err := MarshalJSON(t, false)
		if err != nil {
			return nil, err
		}
		return &jnode{raw: bytes.TrimRight(raw, "\n")}, nil
	}
}

func (n *jnode) clone() *jnode {
	c := *n
	c.vals = make([]*jnode, len(n.vals))
	for i, v := range n.vals {
		c.vals[i] = v.clone()
	}
	c.elems = make([]*jnode, len(n.elems))
	for i, v := range n.elems {
		c.elems[i] = v.clone()
	}
	c.keys = append([]string(nil), n.keys...)
	return &c
}

func (n *jnode) encode() []byte {
	var b bytes.Buffer
	n.write(&b)
	return b.Bytes()
}

// write は n を詰めて書き、各節の文字数を数え直す。
func (n *jnode) write(b *bytes.Buffer) {
	start := b.Len()
	switch n.kind {
	case '{':
		b.WriteByte('{')
		for i, k := range n.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, _ := MarshalJSON(k, false)
			b.Write(bytes.TrimRight(kb, "\n"))
			b.WriteByte(':')
			n.vals[i].write(b)
		}
		b.WriteByte('}')
	case '[':
		b.WriteByte('[')
		for i, e := range n.elems {
			if i > 0 {
				b.WriteByte(',')
			}
			e.write(b)
		}
		b.WriteByte(']')
	default:
		b.Write(n.raw)
	}
	n.size = utf8.RuneCount(b.Bytes()[start:])
}

// list は落とせる一覧の 1 つ: 道（"callers[].callers" のように、添字を [] にしたもの）と、
// 記録（オブジェクトか配列）の一覧の入れ子の深さ。
type jlist struct {
	node  *jnode
	path  string
	depth int
}

// lists は n の下の、記録の一覧（要素がオブジェクトか配列のもの）を集める。値だけの一覧
// （条件の文字列、行番号）は行の一部なので、ここでは集めない。
func (n *jnode) lists(path string, depth int, scalars bool, out *[]jlist) {
	switch n.kind {
	case '{':
		for i, k := range n.keys {
			p := k
			if path != "" {
				p = path + "." + k
			}
			n.vals[i].lists(p, depth, scalars, out)
		}
	case '[':
		records := len(n.elems) > 0 && n.elems[0].kind != 0
		if records != scalars && len(n.elems) > 0 {
			*out = append(*out, jlist{node: n, path: path, depth: depth})
		}
		for _, e := range n.elems {
			e.lists(path+"[]", depth+1, scalars, out)
		}
	}
}

// shrink は n を budget 文字に収まるまで、深い一覧から後ろの要素を落とす。落とした数を
// 道ごとに omitted に足す。記録の一覧で足りなければ、値の一覧、最後に長い文字列を切る。
func (n *jnode) shrink(budget int, omitted map[string]int) {
	n.encode()
	total := n.size
	if total <= budget {
		return
	}
	for _, scalars := range []bool{false, true} {
		var ls []jlist
		n.lists("", 0, scalars, &ls)
		// 深い段から。同じ深さでは大きな一覧から
		sort.SliceStable(ls, func(i, j int) bool {
			if ls[i].depth != ls[j].depth {
				return ls[i].depth > ls[j].depth
			}
			return ls[i].node.size > ls[j].node.size
		})
		for i, l := range ls {
			if total <= budget {
				return
			}
			if i > 0 && l.depth != ls[i-1].depth {
				// 深い段を落とした後は、浅い段の要素の長さを数え直す
				n.encode()
				total = n.size
			}
			keep := 0
			if l.depth == 0 && !scalars {
				keep = 1 // いちばん上の一覧は、少なくとも頭の 1 つを残す
			}
			for len(l.node.elems) > keep && total > budget {
				last := l.node.elems[len(l.node.elems)-1]
				total -= last.size
				if len(l.node.elems) > 1 {
					total-- // ,
				}
				l.node.elems = l.node.elems[:len(l.node.elems)-1]
				omitted[l.path]++
			}
		}
		n.encode()
		total = n.size
	}
	if total > budget {
		n.clipStrings(200)
		n.encode()
	}
}

// clipStrings は max 文字を超える文字列の値を切る（最後の手段）。
func (n *jnode) clipStrings(max int) {
	switch n.kind {
	case '{':
		for _, v := range n.vals {
			v.clipStrings(max)
		}
	case '[':
		for _, e := range n.elems {
			e.clipStrings(max)
		}
	default:
		if len(n.raw) > 0 && n.raw[0] == '"' {
			var s string
			if json.Unmarshal(n.raw, &s) == nil && utf8.RuneCountInString(s) > max {
				raw, _ := MarshalJSON(string([]rune(s)[:max-1])+"…", false)
				n.raw = bytes.TrimRight(raw, "\n")
			}
		}
	}
}

// addCut は答えのオブジェクトの最後に、切ったことの欄を足す。
func (n *jnode) addCut(max int, omitted map[string]int) {
	keys := make([]string, 0, len(omitted))
	for k := range omitted {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	om := &jnode{kind: '{'}
	for _, k := range keys {
		om.keys = append(om.keys, k)
		om.vals = append(om.vals, &jnode{raw: []byte(strconv.Itoa(omitted[k]))})
	}
	cut := &jnode{kind: '{', keys: []string{"max_chars", "omitted"}, vals: []*jnode{{raw: []byte(strconv.Itoa(max))}, om}}
	n.keys = append(n.keys, JSONCutKey)
	n.vals = append(n.vals, cut)
}
