package search

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// 1 つしか定義の無い名前でも、addr、flags、stats のような短い名前は、ほかのファイルの
// ローカル変数と名前が一致するだけで参照に数えられる（GRTAGS は名前で結ぶ）。
// Linux では lib/tests の kunit のテスト関数 addr / flags が mm 全体から「使われて」いた。
//
// 名前の形（小文字だけの短い語）で候補を選び、定義が関数なら使う側の見本のファイルに
// 呼び出し（name(）が、struct / union / enum のタグならその書き方（struct name）が
// 1 つも無いとき、名前が一致しただけの他人として地図から外す。変数の定義は、
// 使い方の形で区別できないので外さない。

var reCommonName = regexp.MustCompile(`^[a-z][a-z0-9]{0,7}$`)

const (
	structCommonMinUsers = 3 // これより少ないファイルからしか使われない名前は調べない
	structCommonSample   = 4 // 使う側を見るファイルの数
)

// dropLocalNames は、ローカル変数との名前の一致だけで結ばれた参照を表から外す。
// 外した名前と参照の数を t に残す（地図に「外した」と書くため）。
func (t *structTables) dropLocalNames(root string) {
	type symInfo struct {
		def   string
		users []string
	}
	info := map[string]*symInfo{}
	for p, e := range t.edges {
		for _, s := range e.syms {
			if !reCommonName.MatchString(s) {
				continue
			}
			si := info[s]
			if si == nil {
				si = &symInfo{def: p.def}
				info[s] = si
			}
			si.users = append(si.users, p.src)
		}
	}
	drop := map[string]bool{}
	for s, si := range info {
		if len(si.users) < structCommonMinUsers {
			continue
		}
		kind := defKindIn(filepath.Join(root, filepath.FromSlash(si.def)), s)
		if kind == "" {
			continue
		}
		sort.Strings(si.users)
		used := false
		for _, u := range si.users[:min(len(si.users), structCommonSample)] {
			if properUseIn(filepath.Join(root, filepath.FromSlash(u)), s, kind) {
				used = true
				break
			}
		}
		if !used {
			drop[s] = true
		}
	}
	if len(drop) == 0 {
		return
	}
	for p, e := range t.edges {
		kept := e.syms[:0]
		for _, s := range e.syms {
			if drop[s] {
				t.localRefs++
				e.count--
				continue
			}
			kept = append(kept, s)
		}
		e.syms = kept
		if e.count <= 0 || len(e.syms) == 0 {
			delete(t.edges, p)
		}
	}
	for s := range drop {
		t.localNames = append(t.localNames, s)
	}
	sort.Strings(t.localNames)
}

// defKindIn は file の中の name の定義が関数（"func"）か、struct / union / enum の
// タグ（"tag"）かを返す。どちらでもない（変数、マクロ、読めない）なら ""。
func defKindIn(file, name string) string {
	lines, err := CachedLines(file)
	if err != nil {
		return ""
	}
	q := regexp.QuoteMeta(name)
	reTag := regexp.MustCompile(`\b(?:struct|union|enum)\s+` + q + `\s*\{?\s*$`)
	for _, fr := range CachedFunctionRanges(file) {
		if fr.Name == name && !fr.Table {
			return "func"
		}
	}
	for _, l := range lines {
		if strings.Contains(l, name) && reTag.MatchString(strings.TrimSpace(l)) {
			return "tag"
		}
	}
	return ""
}

// properUseIn は file の中で name が定義の種類どおりに使われているか（関数なら呼び出し、
// タグなら struct name の形）。
func properUseIn(file, name, kind string) bool {
	lines, err := CachedLines(file)
	if err != nil {
		return true // 読めなければ外さない
	}
	q := regexp.QuoteMeta(name)
	var re *regexp.Regexp
	if kind == "func" {
		// 呼び出しだけを数える。&name や = name はローカル変数でも同じ形になる
		re = regexp.MustCompile(`\b` + q + `\s*\(`)
	} else {
		re = regexp.MustCompile(`\b(?:struct|union|enum)\s+` + q + `\b`)
	}
	for _, l := range CodeLines(lines) {
		if strings.Contains(l, name) && re.MatchString(l) {
			return true
		}
	}
	return false
}
