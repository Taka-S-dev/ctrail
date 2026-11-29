package search

import (
	"strings"
	"unicode"
)

// analysisBlockMaxLines は解析用の上限。実在する関数はまず超えないが、
// 壊れた括弧でファイル末尾まで走るのを防ぐための安全弁として置く。
const analysisBlockMaxLines = 5000

// extractBraceBlockN は maxLines 行を上限にブロックを切り出す。
// 第2戻り値は「上限に当たって途中で止めたか」。呼び出し先の一覧のように
// 全件そろっていることに意味がある用途では、これを見て利用者に伝える。
func extractBraceBlockN(lines []string, startLine, maxLines int, maxLookAhead ...int) (string, bool) {
	lookAhead := 20
	if len(maxLookAhead) > 0 && maxLookAhead[0] > 0 {
		lookAhead = maxLookAhead[0]
	}
	idx := startLine - 1
	if idx < 0 || idx >= len(lines) {
		return "", false
	}

	depth := 0
	started := false
	truncated := false
	var buf []string

	for i := idx; i < len(lines) && i < idx+maxLines; i++ {
		// 上限の最後の行まで来てもブロックが閉じていなければ打ち切り
		if i == idx+maxLines-1 && started && depth > 0 {
			truncated = true
		}
		// { が見つからないまま lookAhead 行経過したら打ち切り（関数プロトタイプ等）
		if !started && i > idx+lookAhead {
			break
		}

		line := lines[i]

		// { より前に ; が来たらプロトタイプ宣言（別の構造体等の { を誤検知しないよう打ち切る）
		if !started && strings.ContainsRune(line, ';') {
			return "", false
		}

		buf = append(buf, line)

		// ブレースをカウント（文字列・コメント内は近似処理）
		inStr := false
		inChar := false
		for j := 0; j < len(line); j++ {
			ch := line[j]
			// エスケープ（'\'' や "\"" 等）は次の1文字ごとスキップ
			if (inStr || inChar) && ch == '\\' {
				j++
				continue
			}
			// 文字列リテラル内はスキップ
			if ch == '"' && !inChar {
				inStr = !inStr
			} else if ch == '\'' && !inStr {
				inChar = !inChar
			} else if !inStr && !inChar {
				if ch == '{' {
					depth++
					started = true
				} else if ch == '}' {
					depth--
				}
			}
		}

		if started && depth <= 0 {
			// 閉じ } の次の行を取り込むのは `typedef struct { ... } Name;` の型名を
			// 拾うためだけ。関数本体に適用すると直後の行（カーネルの
			// EXPORT_SYMBOL_GPL(...) など）まで本体に混ざり、呼び出し先として現れる。
			if i+1 < len(lines) && looksLikeTypeBlock(buf) {
				next := strings.TrimLeftFunc(lines[i+1], unicode.IsSpace)
				if len(next) > 0 && (next[0] == ';' || next[0] == '_' ||
					(next[0] >= 'a' && next[0] <= 'z') ||
					(next[0] >= 'A' && next[0] <= 'Z')) {
					buf = append(buf, lines[i+1])
				}
			}
			break
		}

	}

	if !started {
		return "", false
	}
	return stripCommonIndent(buf), truncated
}

// looksLikeTypeBlock は抽出済みブロックが型定義（typedef / struct / union / enum）かを返す。
// 関数本体と型定義で、閉じ } の次の行を取り込むべきかが変わる。
func looksLikeTypeBlock(block []string) bool {
	for _, l := range block {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") {
			continue
		}
		// 引数に struct を取る関数は無数にあるので、" struct " の含有では判定できない
		// （`int f(struct foo *a, ...)` が型定義扱いになり、閉じ } の次の行、
		//  カーネルなら EXPORT_SYMBOL_GPL(...) が本体に混ざる）。
		// 型定義はキーワードで始まり、かつ { の前に引数リストを持たない。
		if brace := strings.Index(t, "{"); strings.Contains(t[:max(brace, 0)], "(") ||
			(brace < 0 && strings.Contains(t, "(")) {
			return false
		}
		return strings.HasPrefix(t, "typedef") || strings.HasPrefix(t, "struct") ||
			strings.HasPrefix(t, "union") || strings.HasPrefix(t, "enum")
	}
	return false
}

// extractDefineBlock は #define の継続行（末尾 \）を含めて抽出する。
func extractDefineBlock(lines []string, startLine int) string {
	idx := startLine - 1
	if idx < 0 || idx >= len(lines) {
		return ""
	}
	var buf []string
	for i := idx; i < len(lines) && i < idx+30; i++ {
		buf = append(buf, lines[i])
		trimmed := strings.TrimRight(lines[i], " \t")
		if !strings.HasSuffix(trimmed, "\\") {
			break
		}
	}
	return strings.Join(buf, "\n")
}

// stripCommonIndent は共通インデントを除去して可読性を高める。
func stripCommonIndent(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	minIndent := 1<<31 - 1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		cnt := 0
		for _, ch := range l {
			if ch == ' ' {
				cnt++
			} else if ch == '\t' {
				cnt += 4
			} else {
				break
			}
		}
		if cnt < minIndent {
			minIndent = cnt
		}
	}
	if minIndent == 1<<31-1 {
		minIndent = 0
	}

	var sb strings.Builder
	for i, l := range lines {
		stripped := stripLeadingN(l, minIndent)
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(stripped)
	}
	return sb.String()
}

func stripLeadingN(s string, n int) string {
	removed := 0
	for i, ch := range s {
		if removed >= n {
			return s[i:]
		}
		if ch == ' ' {
			removed++
		} else if ch == '\t' {
			removed += 4
		} else {
			break
		}
	}
	return strings.TrimLeft(s, " \t")
}

// ExtractFuncBody は file の targetLine を含む関数全体（コメント込み）を返す。
// 戻り値: (コード本体, 開始行1-indexed, 終了行1-indexed, error)
func ExtractFuncBody(file string, targetLine int) (string, int, int, error) {
	lines, err := CachedLines(file)
	if err != nil {
		return "", 0, 0, err
	}
	if targetLine < 1 || targetLine > len(lines) {
		return "", 0, 0, nil
	}
	idx := targetLine - 1

	// 関数の範囲が取れる行は、その範囲をそのまま使う。下の字面のブレース探しは
	// コメントや文字列の中の { } も数え、上へは最寄りの { で止まるので、関数の中の
	// ラベルの後ろの行から引くとその内側のブロックだけを返し（ext4 の namei.c:4020）、
	// 途中で釣り合いが崩れると関数の途中で切れる（ext4_rename が 4039 ではなく 3984 で終わった）
	if fr, ok := enclosingRange(CachedFunctionRanges(file), targetLine); ok {
		start := leadingCommentStart(lines, fr.Start-1)
		return strings.Join(lines[start:fr.End], "\n"), start + 1, fr.End, nil
	}

	// 上方向に { を探してブロック開始を見つける
	blockStartIdx := -1
	depth := 0
	for i := idx; i >= 0 && i > idx-500; i-- {
		line := lines[i]
		for j := len(line) - 1; j >= 0; j-- {
			ch := line[j]
			if ch == '}' {
				depth++
			} else if ch == '{' {
				depth--
				if depth < 0 {
					blockStartIdx = i
					goto foundStart
				}
			}
		}
	}
foundStart:
	if blockStartIdx < 0 {
		// targetLine が関数シグネチャ行 (Linux kernel スタイル:
		//   void foo(...)
		//   {                ← { は次行以降
		// ) のとき、上方向 scan は失敗する。下方向に lookAhead 行だけ { を探す。
		// 途中で ; に当たったら関数定義ではない (prototype 呼び出し等) ので諦める。
		const lookAheadLines = 30
		for i := idx; i < len(lines) && i < idx+lookAheadLines; i++ {
			line := lines[i]
			scIdx := strings.IndexRune(line, ';')
			brIdx := strings.IndexRune(line, '{')
			if scIdx >= 0 && (brIdx < 0 || scIdx < brIdx) {
				// ; が先 (または { 無し) → 関数定義ではない
				break
			}
			if brIdx >= 0 {
				blockStartIdx = i
				break
			}
		}
	}
	if blockStartIdx < 0 {
		// 上下どちらにも { が無い → targetLine 周辺だけ返す
		s := funcMax(0, idx-2)
		e := funcMin(len(lines)-1, idx+2)
		return strings.Join(lines[s:e+1], "\n"), s + 1, e + 1, nil
	}

	// { より前の関数シグネチャ行を含める
	sigStart := blockStartIdx
	for i := blockStartIdx - 1; i >= 0 && i >= blockStartIdx-10; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasSuffix(trimmed, "}") || strings.HasSuffix(trimmed, ";") {
			break
		}
		sigStart = i
	}

	commentStart := leadingCommentStart(lines, sigStart)

	// 下方向に対応する } を探す
	depth = 0
	closeIdx := -1
	for i := blockStartIdx; i < len(lines) && i < blockStartIdx+2000; i++ {
		for _, ch := range lines[i] {
			if ch == '{' {
				depth++
			} else if ch == '}' {
				depth--
				if depth <= 0 {
					closeIdx = i
					goto foundEnd
				}
			}
		}
	}
foundEnd:
	if closeIdx < 0 {
		closeIdx = funcMin(len(lines)-1, blockStartIdx+200)
	}

	return strings.Join(lines[commentStart:closeIdx+1], "\n"), commentStart + 1, closeIdx + 1, nil
}

// leadingCommentStart は sigStart（0-indexed）の直前に続くコメント（/** ... */ や //）の
// 先頭行を返す。コメントが無ければ sigStart。
func leadingCommentStart(lines []string, sigStart int) int {
	commentStart := sigStart
	for i := sigStart - 1; i >= 0 && i >= sigStart-30; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			break
		}
		if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") ||
			strings.HasPrefix(trimmed, "/*") || strings.HasSuffix(trimmed, "*/") {
			commentStart = i
		} else {
			break
		}
	}
	return commentStart
}

// enclosingRange は line を含む関数の範囲を返す（frs は Start 昇順で重ならない）。
func enclosingRange(frs []FuncRange, line int) (FuncRange, bool) {
	for _, fr := range frs {
		if fr.Start > line {
			break
		}
		if line <= fr.End {
			return fr, true
		}
	}
	return FuncRange{}, false
}

func funcMax(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func funcMin(a, b int) int {
	if a < b {
		return a
	}
	return b
}
