package engine

import (
	"strings"
	"unicode/utf8"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// 本体を開かずに済む付け足し（def --info、callees --info）: 関数のシグネチャ全体と、
// 直前のコメント。マクロなら継続行まで含めた #define。

const (
	sigMax = 300
	docMax = 400
)

// signatureAt は file の line 行の定義のシグネチャ（戻り値の型の行から { か ; の前まで）と、
// その前にあるコメントを返す。
func signatureAt(absFile string, line int, kind string) (sig, doc string) {
	lines, err := search.CachedLines(absFile)
	if err != nil || line < 1 || line > len(lines) {
		return "", ""
	}
	if kind == "define" {
		var b strings.Builder
		for i := line; i <= len(lines) && i < line+20; i++ {
			l := strings.TrimRight(lines[i-1], " \t\r")
			cont := strings.HasSuffix(l, "\\")
			b.WriteString(strings.TrimSuffix(l, "\\") + " ")
			if !cont {
				break
			}
		}
		return clipText(squash(b.String()), sigMax), leadingComment(lines, line)
	}
	start := line
	for start > 1 && start > line-3 {
		p := strings.TrimSpace(lines[start-2])
		if p == "" || strings.HasPrefix(p, "#") || strings.HasSuffix(p, ";") || strings.HasSuffix(p, "}") ||
			strings.HasSuffix(p, "{") || strings.HasSuffix(p, "*/") || strings.HasPrefix(p, "//") {
			break
		}
		start--
	}
	var b strings.Builder
	for i := start; i <= len(lines) && i < start+15; i++ {
		l := lines[i-1]
		if j := strings.IndexAny(l, "{;"); j >= 0 {
			b.WriteString(l[:j])
			break
		}
		b.WriteString(l + " ")
	}
	return clipText(squash(b.String()), sigMax), leadingComment(lines, start)
}

// leadingComment は start 行のすぐ上のコメント（/* */ の塊か、続いた // の行）。
func leadingComment(lines []string, start int) string {
	i := start - 1
	for i >= 1 && strings.TrimSpace(lines[i-1]) == "" && i > start-2 {
		i--
	}
	if i < 1 {
		return ""
	}
	last := strings.TrimSpace(lines[i-1])
	var parts []string
	switch {
	case strings.HasSuffix(last, "*/"):
		opened := false
		for j := i; j >= 1 && j > i-60; j-- {
			parts = append([]string{lines[j-1]}, parts...)
			if k := strings.Index(lines[j-1], "/*"); k >= 0 {
				// コードの後ろのコメント（`#define A 1 /* first */`）は、その行の説明
				opened = strings.TrimSpace(lines[j-1][:k]) == ""
				break
			}
		}
		if !opened {
			return ""
		}
	case strings.HasPrefix(last, "//"):
		for j := i; j >= 1 && j > i-15 && strings.HasPrefix(strings.TrimSpace(lines[j-1]), "//"); j-- {
			parts = append([]string{lines[j-1]}, parts...)
		}
	default:
		return ""
	}
	var words []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		for _, cut := range []string{"/**", "/*!", "/*", "*/", "///", "//!", "//"} {
			p = strings.ReplaceAll(p, cut, " ")
		}
		p = strings.TrimLeft(strings.TrimSpace(p), "* ")
		if p != "" {
			words = append(words, p)
		}
	}
	return clipText(strings.Join(words, " "), docMax)
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// clipText は s を n バイトまでに縮める。文字の途中では切らない（日本語のコメント）。
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - 3
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}
