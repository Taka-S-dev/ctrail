package engine

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/proc"
	"github.com/Taka-S-dev/ctrail/internal/search"
)

// coverage.go は status --coverage: ソースらしいファイルのうち、gtags と ctags の索引に
// 入っていないものを拡張子ごと・上のディレクトリごとに数える。Pro*C（.pc）、ECPG（.pgc）、
// lex/yacc（.l/.y）、X マクロの表（.def）、取り込み断片（.inc）にある呼び出しや定義は、
// 索引に入らないと callers・refs・def に出ない。そのことを答えの前に知らせる。

// Coverage は索引に入らないファイルの数え上げ。
type Coverage struct {
	Files int `json:"files"` // 見たソースらしいファイルの数
	// Gtags は GPATH を読めたこと、Ctags は ctags の拡張子の対応を読めたこと。読めなかった
	// 索引の欄は数えない（0 を「全部入っている」と読まない）
	Gtags    bool          `json:"gtags"`
	Ctags    bool          `json:"ctags"`
	NotGtags int           `json:"not_in_gtags"`
	NotCtags int           `json:"not_in_ctags"`
	ByExt    []CoverageRow `json:"by_ext"`
	ByDir    []CoverageRow `json:"by_dir"`
	Examples []string      `json:"examples,omitempty"` // どちらの索引にも無いファイル（最初の数件）
	Hints    []string      `json:"hints,omitempty"`
}

// CoverageRow は拡張子か上のディレクトリ 1 つの数。
type CoverageRow struct {
	Key      string `json:"key"`
	Files    int    `json:"files"`
	NotGtags int    `json:"not_in_gtags"`
	NotCtags int    `json:"not_in_ctags"`
}

const (
	coverageExamples = 8
	coverageRows     = 20
)

// IndexCoverage はツリーを歩き、ソースらしいファイルが gtags と ctags の索引に入っているかを
// 数える。gtags は GPATH の一覧（global -P）と、ctags は索引を作るときと同じ言語（C, C++）の
// 拡張子の対応と比べる。
func (e *Engine) IndexCoverage(ctx context.Context) Coverage {
	var c Coverage
	var inGtags map[string]bool
	if search.GtagsInPath() && search.GtagsIndexed(e.Root) {
		if p, err := search.GtagsIndexedPaths(ctx, e.Root); err == nil {
			inGtags, c.Gtags = p, true
		}
	}
	ctagsExts, ctagsOK := ctagsExtensions()
	c.Ctags = ctagsOK && search.CtagsIndexed(e.Root)
	byExt := map[string]*CoverageRow{}
	byDir := map[string]*CoverageRow{}
	row := func(m map[string]*CoverageRow, k string) *CoverageRow {
		r, ok := m[k]
		if !ok {
			r = &CoverageRow{Key: k}
			m[k] = r
		}
		return r
	}
	search.WalkTreeFiles(e.Root, func(path string, _ fs.DirEntry) bool {
		if ctx.Err() != nil {
			return false
		}
		if !search.SourceLike(path) {
			return true
		}
		rel := e.Rel(path)
		c.Files++
		ext := strings.ToLower(filepath.Ext(path))
		noG := c.Gtags && !inGtags[search.FileKey(rel)]
		noC := c.Ctags && !ctagsExts[search.FileKey(filepath.Ext(path))]
		if !noG && !noC {
			return true
		}
		top := topDir(rel)
		for _, r := range []*CoverageRow{row(byExt, ext), row(byDir, top)} {
			r.Files++
			if noG {
				r.NotGtags++
			}
			if noC {
				r.NotCtags++
			}
		}
		if noG {
			c.NotGtags++
		}
		if noC {
			c.NotCtags++
		}
		if (noG || !c.Gtags) && (noC || !c.Ctags) && len(c.Examples) < coverageExamples {
			c.Examples = append(c.Examples, rel)
		}
		return true
	})
	c.ByExt = sortedRows(byExt)
	c.ByDir = sortedRows(byDir)
	c.Hints = coverageHints(c, ctagsExts)
	return c
}

func sortedRows(m map[string]*CoverageRow) []CoverageRow {
	out := []CoverageRow{}
	for _, r := range m {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Files != out[j].Files {
			return out[i].Files > out[j].Files
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > coverageRows {
		out = out[:coverageRows]
	}
	return out
}

func coverageHints(c Coverage, ctagsExts map[string]bool) []string {
	var hs []string
	if !c.Gtags {
		hs = append(hs, "the gtags index could not be listed (no index, or global failed), so files missing from it are not counted")
	}
	if !c.Ctags {
		hs = append(hs, "the ctags index or Universal Ctags is missing, so files missing from it are not counted")
	}
	var cKind, neither, oneOnly []string
	for _, r := range c.ByExt {
		missG := !c.Gtags || r.NotGtags > 0
		missC := !c.Ctags || r.NotCtags > 0
		switch {
		case search.KindOf("x"+r.Key) != search.KindOther && !(c.Ctags && !ctagsExts[search.FileKey(r.Key)]):
			cKind = append(cKind, r.Key)
		case missG && missC:
			neither = append(neither, r.Key)
		default:
			oneOnly = append(oneOnly, r.Key)
		}
	}
	if len(cKind) > 0 && c.NotGtags > 0 {
		hs = append(hs, fmt.Sprintf("C/C++ files missing from GPATH (%s) were added after the index was built or skipped by gtags: run `ctrail index --update`, or `ctrail index` to rebuild", strings.Join(cKind, " ")))
	}
	if len(neither) > 0 {
		ex := strings.TrimPrefix(neither[0], ".")
		hs = append(hs, fmt.Sprintf("code in %s files is seen only by search (text): callers, refs and def miss it. To index such files as C, map the extension for gtags (a langmap in gtags.conf at the root, e.g. langmap=c\\:.c.h.%s) and for ctags (--map-C=+.%s in .ctags.d/*.ctags at the root), then run `ctrail index`", strings.Join(neither, " "), ex, ex))
	}
	if len(oneOnly) > 0 {
		hs = append(hs, fmt.Sprintf("%s files are in only one of the indexes: answers from the other one (gtags: callers and refs; ctags: sym, enum, value) miss them", strings.Join(oneOnly, " ")))
	}
	return hs
}

// ctagsExtensions は Universal Ctags が C と C++ として読む拡張子（FileKey の形）。索引を
// 作るときと同じ言語。ctags が無いか Universal Ctags でなければ ok=false。
func ctagsExtensions() (map[string]bool, bool) {
	bin, universal, ok := findCtagsBin()
	if !ok || !universal {
		return nil, false
	}
	exts := map[string]bool{}
	for _, lang := range []string{"C", "C++"} {
		out, err := proc.Command(bin, "--list-maps="+lang).Output()
		if err != nil {
			return nil, false
		}
		for _, f := range strings.Fields(string(out)) {
			if strings.HasPrefix(f, "*.") {
				exts[search.FileKey(f[1:])] = true
			}
		}
	}
	return exts, len(exts) > 0
}

// topDir は、数え上げに使う上のディレクトリ（2 段まで: src/backend/、drivers/net/）。
func topDir(rel string) string {
	parts := strings.SplitN(rel, "/", 3)
	switch len(parts) {
	case 1:
		return "./"
	case 2:
		return parts[0] + "/"
	}
	return parts[0] + "/" + parts[1] + "/"
}
