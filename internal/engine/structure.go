package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// StructureResult はツリーの部分どうしの参照の地図（gtags の索引から畳んだもの）。
type StructureResult struct {
	Root  string `json:"root"`
	Built bool   `json:"built"`
	Stale bool   `json:"stale,omitempty"`
	Focus string `json:"focus,omitempty"`
	// 全体図: "from>to:count" の並び（被参照の多い順）
	Edges []string `json:"edges,omitempty"`
	Total int      `json:"total_edges,omitempty"`
	// focus のとき: 外から入る所、中どうし、外へ頼る所（それぞれ top 件まで）
	Incoming []string `json:"incoming,omitempty"`
	Internal []string `json:"internal,omitempty"`
	Outgoing []string `json:"outgoing,omitempty"`
	// 切り詰める前の件数。並びが top で切れていても、全体の大きさが分かるように
	Counts    *FocusCounts `json:"counts,omitempty"`
	Files     int          `json:"files,omitempty"`
	FilesOpen int          `json:"files_open,omitempty"`
	// 同名の実装が複数あって、どれを指すか決められず外したシンボル
	SameName     int `json:"same_name,omitempty"`
	SameNameRefs int `json:"same_name_refs,omitempty"`
	// LocalNames は、ローカル変数と名前が一致しただけとして外した名前（数と見本）と参照の数
	LocalNames  int      `json:"local_names,omitempty"`
	LocalRefs   int      `json:"local_refs,omitempty"`
	LocalSample []string `json:"local_sample,omitempty"`
	IndexMB     int64    `json:"index_mb,omitempty"`
	Hint        string   `json:"hint,omitempty"`
	// 全体図を一律に畳んだ深さ（0 は自動で、出さない）
	Depth int `json:"depth,omitempty"`
	// focus の中をファイル単位で並べたか
	FileLevel bool `json:"file_level,omitempty"`
	// from/to を渡したとき: その1エッジをまたぐシンボル。地図は数しか見せないので、
	// 「A が B から何を使うか」はここで引いて def / callers へ渡す
	Edge *StructureEdge `json:"edge,omitempty"`
}

// StructureEdge は地図の1エッジ（from>to）の中身。
type StructureEdge struct {
	From    string                `json:"from"`
	To      string                `json:"to"`
	Symbols []StructureEdgeSymbol `json:"symbols"`
	// Total は切り詰める前のシンボル数、Truncated は top で切った数。
	// 切ったことを黙らない（全部だと思って読まれると、使っていないと誤読される）
	Total     int `json:"total"`
	Truncated int `json:"truncated,omitempty"`
}

// StructureEdgeSymbol はエッジをまたぐシンボル1つと、定義・使う側のファイル。
type StructureEdgeSymbol struct {
	Name string `json:"name"`
	File string `json:"file"`
	// Users は from 側で使っているファイル（先頭 structEdgeUsersMax 件）、
	// UsersTotal は切る前の数
	Users      []string `json:"users,omitempty"`
	UsersTotal int      `json:"users_total"`
}

// StructureOptions は structure の問い方。
type StructureOptions struct {
	Focus string
	Top   int
	// Depth は全体図を畳む深さ。0 は自動（重い塊を割って並べる）
	Depth int
	// Files は focus の中をサブディレクトリで畳まず、ファイルごとに並べる
	Files bool
	// From / To は地図に出たエッジのラベル。両方渡すとそのエッジの中身を返す
	From, To string
}

const (
	// structMaxDepth は --depth の上限。これより深いディレクトリはまず無く、
	// 大きな値は打ち間違いと見なして断る（黙ってファイル単位に落とさない）
	structMaxDepth = 20
	// structEdgeTop はエッジの中身の既定の行数。1エッジのシンボルは linux でも
	// 最大 234 で、既定でその大半が見えるようにする
	structEdgeTop = 100
	// structEdgeUsersMax は1シンボルに添える使う側ファイルの数。全部は users_total で数だけ
	structEdgeUsersMax = 3
)

// CheckStructureOptions は組み合わせの誤りを返す。黙って片方を捨てると、
// 頼んだ畳み方と違う地図を正しいものとして読ませてしまう。
func CheckStructureOptions(o StructureOptions) error {
	switch {
	case o.Depth < 0 || o.Depth > structMaxDepth:
		return fmt.Errorf("depth must be between 0 (automatic) and %d, not %d", structMaxDepth, o.Depth)
	case o.Depth > 0 && o.Focus != "":
		return errors.New("depth folds the whole-tree map; a focus folds its own part, so use one or the other")
	case o.Files && o.Focus == "":
		return errors.New("files lists the files inside a focus; give the focus directory too")
	case (o.From == "") != (o.To == ""):
		return errors.New("an edge needs both from and to (the two labels of one from>to line)")
	}
	return nil
}

// FocusCounts は focus の各並びの、切り詰める前の件数。
type FocusCounts struct {
	Incoming int `json:"incoming"`
	Internal int `json:"internal"`
	Outgoing int `json:"outgoing"`
}

// Structure はどの部分がどの部分を参照しているかを返す。focus を渡すとその部分だけ。
// 地図は作るのが重い（小さなツリーで数秒、カーネル規模で約1分）ので、無ければ
// 自分では作らず、built=false と見込みの時間を返す。
func (e *Engine) Structure(ctx context.Context, focus string, top int) (StructureResult, error) {
	return e.StructureWith(ctx, StructureOptions{Focus: focus, Top: top})
}

// StructureWith は Structure に、全体図の深さ・ファイル単位の focus・1エッジの中身を足した版。
func (e *Engine) StructureWith(ctx context.Context, o StructureOptions) (StructureResult, error) {
	focus, top := o.Focus, o.Top
	res := StructureResult{Root: filepath.ToSlash(e.Root), Focus: focus, Depth: o.Depth, FileLevel: o.Files}
	if err := CheckStructureOptions(o); err != nil {
		return res, err
	}
	if !search.GtagsIndexed(e.Root) {
		res.Hint = "the structure map is folded from the gtags index, and there is none; run `ctrail index` first"
		return res, nil
	}
	var err error
	switch {
	case o.From != "":
		var m *search.StructEdgeMembers
		from, to := filepath.ToSlash(o.From), filepath.ToSlash(o.To)
		if m, err = search.StructEdgeSymbolsAt(ctx, e.Root, focus, from, to, o.Files, o.Depth); err == nil {
			res.Built = true
			if top <= 0 {
				top = structEdgeTop
			}
			res.Edge = edgeResult(from, to, m.Symbols, top)
			res.SameName, res.SameNameRefs = m.Omitted.SameName, m.Omitted.SameNameRefs
			res.LocalNames, res.LocalRefs, res.LocalSample = m.Omitted.LocalNames, m.Omitted.LocalRefs, m.Omitted.LocalSample
			if res.Edge.Total == 0 {
				res.Hint = "no symbol crosses this edge; copy from and to from a structure answer asked the same way (same focus, files and depth)"
			} else {
				res.Hint = "pass a name to def (where it is) or callers (who calls it); the map is name-based and does not see calls through function pointers"
			}
		}
	case focus != "":
		if top <= 0 {
			top = 40
		}
		var f *search.StructFocus
		if o.Files {
			f, err = search.StructMapFocusFiles(ctx, e.Root, focus)
		} else {
			f, err = search.StructMapFocus(ctx, e.Root, focus)
		}
		if err == nil {
			res.Built = true
			res.Incoming = search.BriefEdges(f.Incoming, top)
			res.Internal = search.BriefEdges(f.Internal, top)
			res.Outgoing = search.BriefEdges(f.Outgoing, top)
			res.Counts = &FocusCounts{Incoming: len(f.Incoming), Internal: len(f.Internal), Outgoing: len(f.Outgoing)}
			res.Files, res.FilesOpen = f.Files, f.FilesOpen
			res.SameName, res.SameNameRefs = f.Omitted.SameName, f.Omitted.SameNameRefs
			res.LocalNames, res.LocalRefs, res.LocalSample = f.Omitted.LocalNames, f.Omitted.LocalRefs, f.Omitted.LocalSample
		}
	default:
		if top <= 0 {
			top = 40
		}
		var ov *search.StructOverview
		if ov, err = search.StructMapOverview(ctx, e.Root, res.Depth); err == nil {
			res.Built = true
			res.Edges = search.BriefEdges(ov.Edges, top)
			res.Total = len(ov.Edges)
			res.SameName, res.SameNameRefs = ov.Omitted.SameName, ov.Omitted.SameNameRefs
			res.LocalNames, res.LocalRefs, res.LocalSample = ov.Omitted.LocalNames, ov.Omitted.LocalRefs, ov.Omitted.LocalSample
		}
	}
	if errors.Is(err, search.ErrRefMapNotBuilt) {
		st := search.RefMapStat(e.Root)
		res.IndexMB = st.IndexMB
		res.Hint = "the structure map is not built yet; build it with `ctrail structure --build` (it reads the whole index)"
		return res, nil
	}
	if err != nil {
		return res, err
	}
	res.Stale = e.gtagsStale()
	return res, nil
}

// edgeResult は1エッジの中身を top 件に切り、切った数を残す。
func edgeResult(from, to string, syms []search.StructEdgeSymbol, top int) *StructureEdge {
	r := &StructureEdge{From: from, To: to, Total: len(syms), Symbols: []StructureEdgeSymbol{}}
	if len(syms) > top {
		r.Truncated = len(syms) - top
		syms = syms[:top]
	}
	for _, s := range syms {
		users := s.Users
		if len(users) > structEdgeUsersMax {
			users = users[:structEdgeUsersMax]
		}
		r.Symbols = append(r.Symbols, StructureEdgeSymbol{Name: s.Name, File: s.File, Users: users, UsersTotal: len(s.Users)})
	}
	return r
}

// BuildStructure は参照の地図を作る（.ctrail/refmap に残す）。
func (e *Engine) BuildStructure(ctx context.Context, progress func(string)) error {
	if progress == nil {
		progress = func(string) {}
	}
	if !search.GtagsIndexed(e.Root) {
		return errors.New("no gtags index; run `ctrail index` first")
	}
	return search.BuildRefMap(ctx, e.Root, progress)
}
