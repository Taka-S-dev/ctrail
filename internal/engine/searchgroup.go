package engine

import (
	"context"
	"errors"
	"path"
	"sort"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// searchgroup.go は search --group / --files: 当たりを一覧にせず、囲む関数・ファイル・
// ディレクトリごとに数える。当たりが数千あるパターンでも、どこに集まっているかを 1 回で見る。

const (
	// searchGroupHitMax は数える当たりの上限（これを超えたら数えるのをやめて、そう言う）
	searchGroupHitMax = 200000
	// searchGroupFuncFiles は囲む関数を調べるファイルの数の上限（関数ごとに数えるとき）
	searchGroupFuncFiles = 3000
)

// SearchGroup は 1 つのまとまり（関数、ファイル、ディレクトリ）と、その中の当たりの数。
type SearchGroup struct {
	Key   string `json:"key"`            // 関数の名前、ファイル、ディレクトリ（/ で終わる）
	File  string `json:"file,omitempty"` // 関数のとき、そのファイル
	Line  int    `json:"line,omitempty"` // 関数のとき、その開始行。ほかは最初の当たりの行
	Count int    `json:"count"`
	// Sample は最初の当たりの行（--files では付けない）
	Sample *Hit `json:"sample,omitempty"`
}

// SearchGroupResult は search --group の答え。
type SearchGroupResult struct {
	Pattern string        `json:"pattern"`
	By      string        `json:"by"` // func / file / dir
	Hits    int           `json:"hits"`
	Files   int           `json:"files"`
	Groups  []SearchGroup `json:"groups"`
	// Shown は Groups に入れたまとまりの数、Total は全部の数（--limit で切ったとき違う）
	Total int `json:"total_groups"`
	// Capped は当たりが上限を超え、それより先を数えなかったこと（数は下限）
	Capped bool `json:"capped,omitempty"`
	// Unscanned は関数ごとに数えるとき、囲む関数を調べなかった（上限を超えた）ファイルの数。
	// その当たりは "(not scanned)" のまとまりに入る
	Unscanned int    `json:"unscanned,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

// SearchGroups はテキストを探し、当たりを by（func / file / dir）ごとに数える。limit は
// 並べるまとまりの数（0 は全部）。数は上限までの全部の当たりで数える（limit の前）。
func (e *Engine) SearchGroups(ctx context.Context, o SearchOptions, by string, limit int, samples bool) (SearchGroupResult, error) {
	res := SearchGroupResult{Pattern: o.Pattern, By: by, Groups: []SearchGroup{}}
	switch by {
	case "func", "file", "dir":
	default:
		return res, errors.New("group must be func, file or dir")
	}
	if o.Pattern == "" {
		return res, errors.New("pattern is required")
	}
	dir, err := e.Dir(o.Dir)
	if err != nil {
		res.Hint = err.Error()
		return res, nil
	}
	matches, err := sortedSearch(ctx, search.Options{
		Pattern:       o.Pattern,
		Dir:           dir,
		CaseSensitive: o.Case || hasUpper(o.Pattern, o.Regex),
		WordRegexp:    o.Word,
		Regex:         o.Regex,
		FileGlob:      o.Glob,
		MaxResults:    searchGroupHitMax + 1,
		ContextLines:  -1,
		Encoding:      o.Encoding,
	})
	if err != nil {
		return res, err
	}
	if len(matches) > searchGroupHitMax {
		matches = matches[:searchGroupHitMax]
		res.Capped = true
	}
	res.Hits = len(matches)
	groups := map[string]*SearchGroup{}
	var order []string
	files := map[string]bool{}
	scanned := map[string]bool{}
	unscanned := map[string]bool{}
	for _, m := range matches {
		rel := e.Rel(m.File)
		files[rel] = true
		g := SearchGroup{Line: m.Line}
		switch by {
		case "file":
			g.Key = rel
		case "dir":
			d := path.Dir(rel)
			if d == "." {
				d = ""
			}
			g.Key = d + "/"
		case "func":
			g.Key, g.File = "(file scope) "+rel, rel
			switch {
			case !isCLike(m.File):
				g.Key = "(not C) " + rel
			case scanned[m.File] || len(scanned) < searchGroupFuncFiles:
				scanned[m.File] = true
				if fr, ok := funcRangeAt(m.File, m.Line); ok {
					g.Key, g.Line = fr.Name+"@"+rel, fr.Start
				}
			default:
				unscanned[m.File] = true
				g.Key = "(not scanned) " + rel
			}
		}
		x, ok := groups[g.Key]
		if !ok {
			x = &SearchGroup{Key: g.Key, File: g.File, Line: g.Line}
			if samples {
				x.Sample = &Hit{File: rel, Line: m.Line, Text: strings.TrimRight(m.Text, "\r\n")}
			}
			groups[g.Key] = x
			order = append(order, g.Key)
		}
		x.Count++
	}
	res.Files = len(files)
	res.Unscanned = len(unscanned)
	for _, k := range order {
		res.Groups = append(res.Groups, *groups[k])
	}
	// 多い順。同じ数なら出てきた順（rg の順はファイルの並び）
	sort.SliceStable(res.Groups, func(i, j int) bool { return res.Groups[i].Count > res.Groups[j].Count })
	if by == "func" {
		for i := range res.Groups {
			if name, _, ok := strings.Cut(res.Groups[i].Key, "@"); ok && !strings.HasPrefix(res.Groups[i].Key, "(") {
				res.Groups[i].Key = name
			}
		}
	}
	res.Total = len(res.Groups)
	if limit > 0 && len(res.Groups) > limit {
		res.Groups = res.Groups[:limit]
	}
	if res.Hits == 0 {
		switch {
		case o.Glob != "" && !search.GlobMatchesAnyFile(ctx, dir, o.Glob):
			res.Hint = "glob '" + o.Glob + "' matched no files under " + e.Rel(dir) + "; fix the glob before concluding the text does not exist"
		case !o.Regex && looksLikeRegex(o.Pattern):
			res.Hint = "the pattern was searched as LITERAL text but looks like a regex; pass --regex if you meant one"
		}
	}
	return res, nil
}
