package search

import (
	"path/filepath"
	"sort"
	"strings"
)

// yacc / bison（.y）と lex / flex（.l）のファイル。規則に付けたアクション（`rule: A B { f(); }`）
// の { } の中は C のコードで、関数を呼んでいる（postgres の bootparse.y が InsertOneTuple を
// 呼ぶ）。C の関数の範囲の走査はこれを関数と見ないので、アクションの中の呼び出しには囲む
// 関数が無く、呼び出し元から消えていた。
//
// アクション 1 つを範囲 1 つにする（Grammar）。名前は yacc なら規則の名前、lex ならパターン。
// 前置き（%{ ... %}）と後ろ（2 つ目の %% の後）は C のコードとして、ふつうに関数を探す。

// grammarKind は file が yacc（'y'）か lex（'l'）か。どちらでもなければ 0。
func grammarKind(file string) byte {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".y", ".yy", ".ypp":
		return 'y'
	case ".l", ".ll", ".lpp":
		return 'l'
	}
	return 0
}

// IsGrammarFile は file が yacc / lex の文法のファイルか。
func IsGrammarFile(file string) bool { return grammarKind(file) != 0 }

// fileSpans は file の関数の範囲。yacc / lex ならアクションの範囲も入る。
func fileSpans(file string, code []string) []funcSpan {
	if k := grammarKind(file); k != 0 {
		return grammarSpans(code, k == 'l')
	}
	return scanFuncSpans(code)
}

// grammarSpans は文法のファイル（code はコメント・文字列を落とした行）の範囲を返す。
// C のコードの部分（前置きと後ろ）の関数と、規則の部分のアクション。
func grammarSpans(code []string, lex bool) []funcSpan {
	// 区切りの %% の行
	var marks []int
	for i, l := range code {
		if strings.TrimSpace(l) == "%%" {
			marks = append(marks, i)
			if len(marks) == 2 {
				break
			}
		}
	}
	if len(marks) == 0 {
		return scanFuncSpans(code)
	}
	rulesFrom, rulesTo := marks[0]+1, len(code)
	if len(marks) == 2 {
		rulesTo = marks[1]
	}
	// C のコードの部分だけを残した行で関数を探す（行の位置は保つ）
	cpart := make([]string, len(code))
	inC, cDepth := false, 0
	for i := 0; i < marks[0]; i++ {
		t := strings.TrimSpace(code[i])
		switch {
		case inC && cDepth == 0 && strings.HasPrefix(t, "%}"):
			inC = false
		case inC && cDepth > 0:
			// %top{ や %code { の中。閉じの } で終わる
			cDepth += strings.Count(t, "{") - strings.Count(t, "}")
			if cDepth <= 0 {
				cDepth, inC = 0, false
				continue
			}
			cpart[i] = code[i]
		case inC:
			cpart[i] = code[i]
		case strings.HasPrefix(t, "%{"):
			inC = true
		case strings.HasPrefix(t, "%top") || strings.HasPrefix(t, "%code"):
			if d := strings.Count(t, "{") - strings.Count(t, "}"); d > 0 {
				inC, cDepth = true, d
			}
		}
	}
	for i := rulesTo + 1; i < len(code); i++ {
		cpart[i] = code[i]
	}
	spans := scanFuncSpans(cpart)
	if lex {
		spans = append(spans, lexActions(code, rulesFrom, rulesTo)...)
	} else {
		spans = append(spans, yaccActions(code, rulesFrom, rulesTo)...)
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].Start < spans[j].Start })
	return spans
}

// yaccActions は規則の部分（code の from〜to-1 行、0 始まり）のアクションの範囲。
// 名前は、そのアクションが属する規則（`name:` の name）。
func yaccActions(code []string, from, to int) []funcSpan {
	var out []funcSpan
	depth := 0
	rule, last := "", ""
	open := 0
	for i := from; i < to; i++ {
		l := code[i]
		for j := 0; j < len(l); j++ {
			c := l[j]
			if depth > 0 {
				switch c {
				case '{':
					depth++
				case '}':
					depth--
					if depth == 0 {
						out = append(out, funcSpan{Name: rule, Start: open, End: i + 1, Grammar: true})
					}
				}
				continue
			}
			switch {
			case c == '{':
				depth, open = 1, i+1
			case c == ':' && last != "":
				rule = last
			case isIdentByte(c):
				k := j
				for k < len(l) && (isIdentByte(l[k]) || l[k] == '.') {
					k++
				}
				// %prec や %empty の後ろの語は規則の名前にならない
				if j > 0 && l[j-1] == '%' {
					last = ""
				} else {
					last = l[j:k]
				}
				j = k - 1
			case c == ' ' || c == '\t':
			default:
				last = ""
			}
		}
	}
	return out
}

// lexActions は lex の規則の部分のアクションの範囲。名前はパターン（長ければ切る）。
// `<xc>{` で始まる開始条件のまとまりの { と、それを閉じる } は数えない。
func lexActions(code []string, from, to int) []funcSpan {
	var out []funcSpan
	depth := 0
	name := ""
	open := 0
	for i := from; i < to; i++ {
		l := code[i]
		rest := l
		if depth == 0 {
			t := strings.TrimSpace(l)
			// 空行と、まとまりの閉じ
			if t == "" || strings.HasPrefix(t, "}") {
				continue
			}
			end := lexPatternEnd(l)
			pat := l[:end]
			if l[0] == ' ' || l[0] == '\t' {
				// インデントした行はそのまま写される C のコード。ただし文字列だけのパターン
				// （`"*/"  { ... }`）は、文字列を落とした行ではインデントした { に見える
				if !strings.HasPrefix(t, "{") {
					continue
				}
				end, pat = len(l)-len(t), "(pattern)"
			}
			after := strings.TrimSpace(l[end:])
			if strings.HasSuffix(pat, ">{") && after == "" {
				continue // `<xc>{` 開始条件のまとまり
			}
			if after == "" || after == "|" {
				continue // 次の規則と同じアクション
			}
			name = pat
			if len(name) > 40 {
				name = name[:40] + "…"
			}
			if after[0] != '{' {
				// { の無い 1 行のアクション（`{space}  return WS;`）
				out = append(out, funcSpan{Name: name, Start: i + 1, End: i + 1, Grammar: true})
				continue
			}
			open = i + 1
			rest = after
		}
		for j := 0; j < len(rest); j++ {
			switch rest[j] {
			case '{':
				depth++
			case '}':
				if depth > 0 {
					depth--
					if depth == 0 {
						out = append(out, funcSpan{Name: name, Start: open, End: i + 1, Grammar: true})
					}
				}
			}
		}
	}
	return out
}

// lexPatternEnd は行の頭から始まる lex のパターンの終わり（最初の、括りの外の空白）の位置。
// [...]、"..."、{name}、\x と、頭の <開始条件> を飛ばす。
func lexPatternEnd(l string) int {
	j := 0
	if strings.HasPrefix(l, "<") {
		if k := strings.Index(l, ">"); k > 0 {
			j = k + 1
		}
	}
	for j < len(l) {
		switch c := l[j]; c {
		case ' ', '\t':
			return j
		case '\\':
			j += 2
		case '[':
			k := j + 1
			if k < len(l) && l[k] == '^' {
				k++
			}
			if k < len(l) && l[k] == ']' {
				k++
			}
			for k < len(l) && l[k] != ']' {
				if l[k] == '\\' {
					k++
				}
				k++
			}
			j = k + 1
		case '"':
			k := j + 1
			for k < len(l) && l[k] != '"' {
				if l[k] == '\\' {
					k++
				}
				k++
			}
			j = k + 1
		case '{':
			k := strings.IndexByte(l[j:], '}')
			if k < 0 {
				return len(l)
			}
			j += k + 1
		default:
			j++
		}
	}
	if j > len(l) {
		j = len(l)
	}
	return j
}
