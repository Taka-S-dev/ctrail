package search

import (
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Profile はビルドの設定: どの名前が定義され、どの名前が定義されないか。
// 書かれていない名前は分からない（Closed のときだけ定義されないとみなす）。
//
// 読める形は 3 つ。--define / --undef で 1 つずつ、Linux の .config
// （CONFIG_X=y / m / "文字列" / 数、`# CONFIG_X is not set`）、#define の並んだ
// ヘッダー（autoconf.h、pg_config.h。`/* #undef X */` は定義されない印）。
// Kconfig の select / depends on は辿らない。.config に書かれた値だけを使う。
type Profile struct {
	macros map[string]macroDef
	// Closed は書かれていない名前を定義されないとみなす（2 値の評価。テストと古い呼び出し）
	Closed bool
	// Sources は設定の出どころ（読んだファイル、--define の数など）。答えに添える
	Sources []string

	keyOnce sync.Once
	key     string

	// origin は名前ごとの出どころ（読んだファイルの名前か --define）。値を答えに使うときに添える
	origin map[string]string
	// loading は今読んでいる設定ファイルの名前（空なら --define / --undef）
	loading string
}

// NewProfile は空の設定を作る。
func NewProfile() *Profile {
	return &Profile{macros: map[string]macroDef{}, origin: map[string]string{}}
}

func (p *Profile) setOrigin(name string) {
	if p.origin == nil {
		p.origin = map[string]string{}
	}
	if p.loading != "" {
		p.origin[name] = p.loading
	} else {
		p.origin[name] = "--define/--undef"
	}
}

// Define は name を value として定義する（値が空なら 1。-D と同じ）。
func (p *Profile) Define(name, value string) {
	if value == "" {
		value = "1"
	}
	p.macros[name] = macroDef{state: 1, value: value}
	p.setOrigin(name)
}

// defineRaw は値を書き換えずに定義する（ヘッダーの `#define X` は値が空のまま）。
func (p *Profile) defineRaw(name, value string) {
	p.macros[name] = macroDef{state: 1, value: value}
	p.setOrigin(name)
}

// Undef は name を定義されないものにする。
func (p *Profile) Undef(name string) {
	p.macros[name] = macroDef{state: -1}
	p.setOrigin(name)
}

// AddFlags は -D と -U の並び（NAME、NAME=VALUE）を、出どころ origin として足す
// （compile_commands.json から読んだもの）。足した名前の数を返す。
func (p *Profile) AddFlags(defines, undefs []string, origin string) int {
	p.loading = origin
	defer func() { p.loading = "" }()
	n := 0
	for _, d := range defines {
		if name, val, err := ParseDefineArg(d); err == nil {
			p.Define(name, val)
			n++
		}
	}
	for _, u := range undefs {
		if name, _, err := ParseDefineArg(u); err == nil {
			p.Undef(name)
			n++
		}
	}
	return n
}

// Lookup は名前の設定での状態を返す。state は 1 = 定義あり（value はその値。ヘッダーの
// `#define X` なら空）、-1 = 定義されない、0 = 設定に書かれていない。origin は出どころ。
func (p *Profile) Lookup(name string) (state int, value, origin string) {
	if p == nil {
		return 0, "", ""
	}
	d, ok := p.macros[name]
	if !ok {
		if p.Closed {
			return -1, "", ""
		}
		return 0, "", ""
	}
	return int(d.state), d.value, p.origin[name]
}

// Resolver は名前を値の式へ引く関数 next の前に、設定を見る関数を返す。設定が値を
// 与える名前はその値、定義されないとする名前は値なし、書かれていない名前は next に任せる。
func (p *Profile) Resolver(next func(string) (string, bool)) func(string) (string, bool) {
	if p.Empty() {
		return next
	}
	return func(name string) (string, bool) {
		switch st, v, _ := p.Lookup(name); st {
		case 1:
			return v, strings.TrimSpace(v) != ""
		case -1:
			return "", false
		}
		if next == nil {
			return "", false
		}
		return next(name)
	}
}

// Len は設定に書かれた名前の数。
func (p *Profile) Len() int { return len(p.macros) }

// Empty は設定が何も言っていないか。
func (p *Profile) Empty() bool { return p == nil || len(p.macros) == 0 }

// Key は設定の中身から作る印。評価の控えを設定ごとに分けるのに使う。
// 作った後で設定を書き換えないこと。
func (p *Profile) Key() string {
	p.keyOnce.Do(func() {
		names := make([]string, 0, len(p.macros))
		for n := range p.macros {
			names = append(names, n)
		}
		sort.Strings(names)
		h := fnv.New64a()
		if p.Closed {
			h.Write([]byte("closed\n"))
		}
		for _, n := range names {
			d := p.macros[n]
			fmt.Fprintf(h, "%s\x00%d\x00%s\n", n, d.state, d.value)
		}
		p.key = strconv.FormatUint(h.Sum64(), 16)
	})
	return p.key
}

// Describe は名前の設定での値を短く言う（"X=1"、"X undefined"、"X not given"）。
func (p *Profile) Describe(name string) string {
	d, ok := p.macros[name]
	switch {
	case !ok && p.Closed, ok && d.state == -1:
		return name + " undefined"
	case !ok:
		return name + " not given"
	case d.value == "":
		return name + " defined"
	}
	return name + "=" + d.value
}

// Known は名前が設定に書かれているか。
func (p *Profile) Known(name string) bool {
	_, ok := p.macros[name]
	return ok
}

// Clone は設定を写す（既定の設定に足すとき、元を変えないため）。
func (p *Profile) Clone() *Profile {
	q := NewProfile()
	q.Closed = p.Closed
	for k, v := range p.macros {
		q.macros[k] = v
	}
	for k, v := range p.origin {
		q.origin[k] = v
	}
	q.Sources = append([]string(nil), p.Sources...)
	return q
}

// ParseDefineArg は --define の値 NAME[=VALUE] を分ける。
func ParseDefineArg(s string) (string, string, error) {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "-D"))
	name, value := s, ""
	if i := strings.Index(s, "="); i >= 0 {
		name, value = s[:i], s[i+1:]
	}
	if !reMacroName.MatchString(name) {
		return "", "", fmt.Errorf("not a macro name: %q (want NAME or NAME=VALUE)", s)
	}
	return name, value, nil
}

var reMacroName = regexp.MustCompile(`^[A-Za-z_]\w*$`)

var (
	reKconfigSet   = regexp.MustCompile(`^(CONFIG_\w+)=(.*)$`)
	reKconfigUnset = regexp.MustCompile(`^#\s*(CONFIG_\w+) is not set\s*$`)
	reHeaderUndef  = regexp.MustCompile(`^/\*\s*#\s*undef\s+([A-Za-z_]\w*)\s*\*/\s*$`)
)

// configTemplatePatterns は configure の雛形のファイル名（configure、cmake、meson が
// config.h を作る元）。
var configTemplatePatterns = []string{"*.h.in", "*.hh.in", "*.hpp.in", "*.h.cmake", "*.h.cmake.in", "*.h.meson", "config.h.in*"}

// IsConfigTemplate は path が configure の雛形（config.h.in、pg_config.h.in、config.h.cmake）か。
// 雛形の #undef X は「configure が決める」印で、「定義されない」ではない。
func IsConfigTemplate(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	for _, g := range configTemplatePatterns {
		if ok, _ := filepath.Match(g, base); ok {
			return true
		}
	}
	return false
}

// LoadConfigFile は .config か #define のヘッダーを読んで設定に足す。
// configure の雛形（*.h.in など）を渡されたら、#undef X と #cmakedefine X は分からない
// ままにし（configure が決める）、値の書かれた #define だけを使って、その旨を Sources に添える。
// どちらの形かは行の書き方で決める（1 つのファイルに両方あってもよい）。
// name は答えに出す名前（空なら path）。
func (p *Profile) LoadConfigFile(path, name string) error {
	if name == "" {
		name = path
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	tmpl := IsConfigTemplate(path)
	p.loading = name
	n, skipped := p.loadConfigText(string(toUTF8(b)), tmpl)
	p.loading = ""
	if tmpl {
		p.Sources = append(p.Sources, fmt.Sprintf("%s (%d names; a configure template: its %d #undef/#cmakedefine lines were left unknown)", name, n, skipped))
		return nil
	}
	if n == 0 {
		return fmt.Errorf("%s: no CONFIG_X=..., # CONFIG_X is not set, #define or #undef lines", name)
	}
	p.Sources = append(p.Sources, fmt.Sprintf("%s (%d names)", name, n))
	return nil
}

// loadConfigText は設定の文章を読み、読めた名前の数を返す。template なら（configure の
// 雛形）#undef X と #cmakedefine X は読まずに数だけ返し、@X@ を値に持つ #define も読まない。
func (p *Profile) loadConfigText(text string, template bool) (int, int) {
	n, skipped := 0, 0
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		if m := reKconfigUnset.FindStringSubmatch(t); m != nil {
			p.Undef(m[1])
			p.Undef(m[1] + "_MODULE")
			n++
			continue
		}
		if m := reKconfigSet.FindStringSubmatch(t); m != nil {
			p.kconfigValue(m[1], strings.TrimSpace(m[2]))
			n++
			continue
		}
		if m := reHeaderUndef.FindStringSubmatch(t); m != nil {
			if template {
				skipped++
				continue
			}
			p.Undef(m[1])
			n++
			continue
		}
		if !strings.HasPrefix(t, "#") {
			continue
		}
		t, cut := joinDirective(lines, &i)
		if cut {
			continue // 長すぎる定義は使わない
		}
		body := strings.TrimSpace(stripDirectiveComment(t[1:]))
		word, rest := directiveWord(body)
		switch word {
		case "define":
			name, val := splitDefine(rest)
			if name == "" || strings.HasPrefix(rest[len(name):], "(") {
				continue // 関数形のマクロは #if の名前としては使わない
			}
			if template && strings.Contains(val, "@") {
				skipped++ // #define X @X@ は configure が値を入れる
				continue
			}
			p.defineRaw(name, val)
			n++
		case "undef":
			if name, _ := directiveWord(rest); name != "" {
				if template {
					skipped++
					continue
				}
				p.Undef(name)
				n++
			}
		case "cmakedefine", "cmakedefine01", "mesondefine":
			skipped++
		}
	}
	return n, skipped
}

// kconfigValue は .config の 1 行を、autoconf.h が作るのと同じ定義にする。
// y は CONFIG_X が 1、m は CONFIG_X_MODULE が 1（CONFIG_X は定義されない）、
// n は両方とも定義されない。文字列と数はそのままの値。
func (p *Profile) kconfigValue(name, v string) {
	switch v {
	case "y":
		p.Define(name, "1")
		p.Undef(name + "_MODULE")
	case "m":
		p.Undef(name)
		p.Define(name+"_MODULE", "1")
	case "n", "":
		p.Undef(name)
		p.Undef(name + "_MODULE")
	default:
		p.defineRaw(name, v)
	}
}
