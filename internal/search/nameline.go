package search

// NameLine は start 行から始まる関数 name の定義で、名前の書かれた行を返す。
// 関数の範囲（FuncRange.Start）は戻り値の型の行から始まる（`void` の次の行に
// `heap_insert(...)`）が、gtags と ctags は名前の行を定義の行とする。行を答えに出すときは
// こちらにそろえ、コマンドごとに 1 行ずれないようにする。見つからなければ start。
func NameLine(absFile string, start int, name string) int {
	if start < 1 || name == "" {
		return start
	}
	lines, err := CachedLines(absFile)
	if err != nil {
		return start
	}
	code := CodeLines(lines[start-1 : min(len(lines), start+8)])
	for i, l := range code {
		for from := 0; ; {
			j := indexWord(l[from:], name)
			if j < 0 {
				break
			}
			k := from + j + len(name)
			for k < len(l) && (l[k] == ' ' || l[k] == '\t') {
				k++
			}
			if k == len(l) || l[k] == '(' {
				return start + i
			}
			from = from + j + len(name)
		}
		if i > 0 && containsByte(l, '{') {
			break // 本体に入った
		}
	}
	return start
}

func containsByte(s string, c byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return true
		}
	}
	return false
}

// indexWord は s の中で語 w が（名前の一部ではなく）最初に出る位置。無ければ -1。
func indexWord(s, w string) int {
	for from := 0; from <= len(s)-len(w); {
		i := -1
		for k := from; k+len(w) <= len(s); k++ {
			if s[k:k+len(w)] == w {
				i = k
				break
			}
		}
		if i < 0 {
			return -1
		}
		j := i + len(w)
		if (i == 0 || !isIdentChar(s[i-1])) && (j == len(s) || !isIdentChar(s[j])) {
			return i
		}
		from = i + 1
	}
	return -1
}
