package search

import (
	"regexp"
	"strconv"
	"strings"
)

// ログの文から、それを出すソースの行を引くための、C の字句と文字列リテラルの読み方。
// 文字列は行をまたいで "a " "b" と分けて書かれ、エスケープ（\" \n）を含むので、
// 行の文字のままでは貼られたログと比べられない。ファイルを字句に分けて、文字列を
// 中身に戻してから比べる。

// CTok は C の字句の 1 つ。
type CTok struct {
	// Kind は 'i'（識別子）、'n'（数）、's'（文字列。Text は引用符の内側のそのまま）、
	// 'c'（文字定数）、'p'（記号 1 文字）、'P'（# で始まる行の始まり）、'E'（その行の終わり）
	Kind byte
	Text string
	Line int // 1 始まり
}

// TokenizeC は lines を字句に分ける。コメントは落とす。# の行は 'P' と 'E' で挟み、
// その中も字句に分ける（#define の本体の文字列も探せるように）。
func TokenizeC(lines []string) []CTok {
	var out []CTok
	inBlock := false
	inDirective := false
	for li, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		ln := li + 1
		i := 0
		if !inBlock && !inDirective {
			t := strings.TrimLeft(line, " \t")
			if strings.HasPrefix(t, "#") {
				out = append(out, CTok{Kind: 'P', Text: "#", Line: ln})
				inDirective = true
				i = len(line) - len(t) + 1
			}
		}
		for i < len(line) {
			c := line[i]
			if inBlock {
				if c == '*' && i+1 < len(line) && line[i+1] == '/' {
					inBlock = false
					i += 2
					continue
				}
				i++
				continue
			}
			switch {
			case c == ' ' || c == '\t' || c == '\f' || c == '\v':
				i++
			case c == '/' && i+1 < len(line) && line[i+1] == '*':
				inBlock = true
				i += 2
			case c == '/' && i+1 < len(line) && line[i+1] == '/':
				i = len(line)
			case c == '"' || c == '\'':
				j := i + 1
				for j < len(line) && line[j] != c {
					if line[j] == '\\' {
						j++
					}
					j++
				}
				end := j
				if end > len(line) {
					end = len(line)
				}
				kind := byte('s')
				if c == '\'' {
					kind = 'c'
				}
				out = append(out, CTok{Kind: kind, Text: line[i+1 : end], Line: ln})
				i = end + 1
			case isIdentStart(c):
				j := i + 1
				for j < len(line) && isIdentChar(line[j]) {
					j++
				}
				w := line[i:j]
				// L"..."、u8"..." などの接頭辞は文字列の一部
				if j < len(line) && (line[j] == '"' || line[j] == '\'') && (w == "L" || w == "u" || w == "U" || w == "u8") {
					i = j
					continue
				}
				out = append(out, CTok{Kind: 'i', Text: w, Line: ln})
				i = j
			case c >= '0' && c <= '9':
				j := i + 1
				for j < len(line) && (isIdentChar(line[j]) || line[j] == '.') {
					j++
				}
				out = append(out, CTok{Kind: 'n', Text: line[i:j], Line: ln})
				i = j
			default:
				out = append(out, CTok{Kind: 'p', Text: line[i : i+1], Line: ln})
				i++
			}
		}
		if inDirective && !strings.HasSuffix(line, "\\") {
			out = append(out, CTok{Kind: 'E', Line: ln})
			inDirective = false
		}
		// 行末の \ は記号として出してしまうので取り除く
		if inDirective && len(out) > 0 && out[len(out)-1].Kind == 'p' && out[len(out)-1].Text == "\\" {
			out = out[:len(out)-1]
		}
	}
	if inDirective {
		out = append(out, CTok{Kind: 'E', Line: len(lines)})
	}
	return out
}

// DecodeCString は文字列リテラルの中身（引用符の内側）のエスケープを戻す。
func DecodeCString(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch e := s[i]; e {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'a', 'b', 'f', 'v':
			b.WriteByte(' ')
		case 'x':
			j := i + 1
			for j < len(s) && j < i+3 && isHex(s[j]) {
				j++
			}
			if v, err := strconv.ParseUint(s[i+1:j], 16, 8); err == nil {
				b.WriteByte(byte(v))
			}
			i = j - 1
		case '0', '1', '2', '3', '4', '5', '6', '7':
			j := i
			for j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7' {
				j++
			}
			// \001 などは表示されない制御の文字（printk の KERN_ の印）
			if v, err := strconv.ParseUint(s[i:j], 8, 8); err == nil && v >= 0x20 {
				b.WriteByte(byte(v))
			}
			i = j - 1
		default:
			b.WriteByte(e) // \" \' \\ \?
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// FmtPart は printf の書式の一部。Spec が空なら Lit はそのままの文字。
type FmtPart struct {
	Lit  string
	Spec string // %s、%08x など、書いてあるとおり
	// Class は値の形。'd' 10 進、'x' 16 進、'f' 小数、'c' 1 文字、'm' errno の文、
	// 's' 何でも（文字列、%pV、文字列のマクロ）
	Class byte
}

var reSpec = regexp.MustCompile(`%[-+ #0']*(?:\d+|\*)?(?:\.(?:\d+|\*)?)?(?:hh|h|ll|l|L|q|j|z|Z|t|I64|I32)?([diouxXeEfFgGaAcsSpnm%])`)

// ParsePrintf は書式を、そのままの文字と値の置き場に分ける。%% は文字の %。
func ParsePrintf(s string) []FmtPart {
	var out []FmtPart
	lit := func(t string) {
		if t == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Spec == "" {
			out[n-1].Lit += t
			return
		}
		out = append(out, FmtPart{Lit: t})
	}
	last := 0
	for _, m := range reSpec.FindAllStringSubmatchIndex(s, -1) {
		lit(s[last:m[0]])
		spec := s[m[0]:m[1]]
		last = m[1]
		conv := s[m[2]]
		var class byte
		switch conv {
		case '%':
			lit("%")
			continue
		case 'd', 'i', 'u':
			class = 'd'
		case 'o', 'x', 'X':
			class = 'x'
		case 'e', 'E', 'f', 'F', 'g', 'G', 'a', 'A':
			class = 'f'
		case 'c':
			class = 'c'
		case 'm':
			class = 'm'
		case 'p':
			// カーネルの %pV、%pI4、%pOF などは、p の後ろに大文字から始まる印が付く
			j := last
			if j < len(s) && s[j] >= 'A' && s[j] <= 'Z' {
				for j < len(s) && isIdentChar(s[j]) {
					j++
				}
				spec += s[last:j]
				last = j
			} else if j < len(s) && strings.IndexByte(kernelPtrExt, s[j]) >= 0 {
				// 小文字の印（%pa %pad %pd2 %pe %pg %phN %pI4 %ps %ptR）は、その後ろの
				// 英数字を 3 文字まで含める（%pages のような書き方はまず無い）
				j++
				for k := 0; k < 3 && j < len(s) && isIdentChar(s[j]) && s[j] != '_'; k++ {
					j++
				}
				spec += s[last:j]
				last = j
			}
			class = 's'
		default:
			class = 's'
		}
		out = append(out, FmtPart{Spec: spec, Class: class})
	}
	lit(s[last:])
	return out
}

// HasPrintfSpec は s に値の置き場（%s、%d、%lu、%m など）があるか。%% と、空白を
// フラグに持つもの（"50% done" の "% d"）は数えない。
func HasPrintfSpec(s string) bool {
	for _, m := range reSpec.FindAllStringSubmatchIndex(s, -1) {
		if s[m[2]] == '%' || strings.Contains(s[m[0]:m[2]], " ") {
			continue
		}
		return true
	}
	return false
}

// kernelPtrExt は Linux の printk で %p の後ろに付く、小文字で始まる印の頭の文字。
const kernelPtrExt = "abdeghimrstx"
