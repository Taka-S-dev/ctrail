package search

import (
	"regexp"
	"strconv"
	"strings"
)

// findContainingBlockStart はメンバー行から逆方向に { を探し、その行の1-indexed行番号を返す。
func findContainingBlockStart(lines []string, memberLine int) int {
	idx := memberLine - 1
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
					return i + 1 // 1-indexed
				}
			}
		}
	}
	return memberLine
}

// enumMemberValue は memberLine（1-indexed）の enum メンバーの値を計算する。
// ブロック開始 { を逆方向に探し、最初のメンバー行から computeEnumValue で数える。
func enumMemberValue(lines []string, memberLine int) (int64, bool) {
	memberIdx := memberLine - 1
	if memberIdx < 0 || memberIdx >= len(lines) {
		return 0, false
	}
	blockStart := findContainingBlockStart(lines, memberLine) - 1 // 0-indexed
	if blockStart < 0 || blockStart >= memberIdx {
		return 0, false
	}
	firstMemberIdx := blockStart + 1
	for i := blockStart; i <= memberIdx; i++ {
		if strings.ContainsRune(lines[i], '{') {
			firstMemberIdx = i + 1
			break
		}
	}
	return computeEnumValue(lines, firstMemberIdx, memberIdx)
}

// reEnumValueLine は enum メンバー1行（コメント除去・トリム済み）にマッチする。
// group1: メンバー名 / group2: = の右辺（あれば）
var reEnumValueLine = regexp.MustCompile(`^([A-Za-z_]\w*)\s*(?:=\s*([^,]+?))?\s*,?$`)

// computeEnumValue は firstMemberIdx..memberIdx（0-indexed）を走査して
// 対象メンバーの enum 値を返す。
// 解釈できない行（式による代入・プリプロセッサ分岐・複数メンバー行等）に
// 当たった時点で ok=false — 間違った値を表示するくらいなら表示しない。
func computeEnumValue(lines []string, firstMemberIdx, memberIdx int) (int64, bool) {
	if firstMemberIdx < 0 || memberIdx >= len(lines) || firstMemberIdx > memberIdx {
		return 0, false
	}
	val := int64(-1) // 最初のメンバーで +1 されて 0 になる
	// メンバーの後ろに複数行コメントが続く形は多い（2行目以降は " * ..." だけの行）。
	// 行単位で除くと続きの行がメンバーに見えず数えるのを諦めてしまうので、状態を持つ
	inComment := false
	for i := firstMemberIdx; i <= memberIdx; i++ {
		code, still := stripCommentsStateful(lines[i], inComment)
		inComment = still
		t := strings.TrimSpace(code)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") {
			return 0, false // #if/#ifdef: どの分岐が生きているか分からない
		}
		m := reEnumValueLine.FindStringSubmatch(t)
		if m == nil {
			return 0, false
		}
		if m[2] != "" {
			// 整数リテラル（10進/16進/8進、負数含む）のみ受理
			n, err := strconv.ParseInt(strings.TrimSpace(m[2]), 0, 64)
			if err != nil {
				return 0, false
			}
			val = n
		} else {
			val++
		}
	}
	return val, true
}
