package render

import (
	"regexp"
	"strconv"
	"strings"
)

// reCallLine は呼び出し元の行の "call 424:"（関数の定義の場所の後に書く、呼び出しの行）。
var reCallLine = regexp.MustCompile(`(?:^|\s)call (\d+):`)

// reLeadLine は、ファイルを書かずに行番号だけで始まる行（exits、locks、callees の行）。
var reLeadLine = regexp.MustCompile(`^\s+(?:\*\s+)?(\d+)[\s,]`)

// reRangeEnd は場所の後ろの "-END"（FILE:START-END の範囲）。
var reRangeEnd = regexp.MustCompile(`^-(\d+)\b`)

// locMark は、行から抜いた場所の跡（周りの句読点を片付けてから消す）。
const locMark = "\x00"

// locTidy は、場所を抜いた跡の周りに残る句読点を片付ける: "(FILE:N)" の "()"、
// "(func; FILE:N)" の "; "、"at FILE:N" の "at"、行の頭の "FILE:N:" の ":"。
var locTidy = strings.NewReplacer(
	" ("+locMark+")", "",
	"("+locMark+")", "",
	"; "+locMark+")", ")",
	"("+locMark+"; ", "(",
	" at "+locMark, "",
	locMark+": ", "",
	locMark, "",
)

// withoutLoc は行 l から場所（l[start:end]、行番号は l[num:end]）を抜いた残りを返す。場所は
// 行の頭に出るので、残りに句読点の跡を残さない。FILE:START-END の範囲は "lines START-END" に
// する（終わりの行も答えのうち）。
func withoutLoc(l string, start, num, end int) string {
	if m := reRangeEnd.FindStringSubmatchIndex(l[end:]); m != nil {
		return l[:start] + "lines " + l[num:end] + "-" + l[end+m[2]:end+m[3]] + l[end+m[1]:]
	}
	return locTidy.Replace(l[:start] + locMark + l[end:])
}

// Locations は文章の答えを、エディタが飛び先の一覧として読める形にする: 場所のある行ごとに
// "FILE:LINE:COL: 行の残り"。行の頭の場所を使い、行番号だけで始まる行（exits などの一覧）は
// 見出しの行に書かれたファイルの行とする。場所の無い行（見出し、hint）は "# " で始まる
// 注釈の行にする（エディタはこれを飛び先にしない）。col は列（1 から、バイト）を返す。
// 分からなければ 1。
func Locations(text string, col func(file string, line int) int) string {
	var b strings.Builder
	file := "" // 見出しの行に書かれたファイル（行番号だけの行の行き先）
	last := "" // すぐ上の行のファイル（"call N:" だけの行の行き先）
	for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		f, n, rest := "", 0, l
		if m := reRowLoc.FindStringSubmatchIndex(l); m != nil {
			f = strings.ReplaceAll(l[m[2]:m[3]], `\`, "/")
			n, _ = strconv.Atoi(l[m[4]:m[5]])
			rest = withoutLoc(l, m[2], m[4], m[5])
		}
		indented := strings.HasPrefix(l, " ")
		if !indented && f != "" {
			// 見出し: 続く行番号だけの行の行き先
			file = f
		}
		if m := reLeadLine.FindStringSubmatchIndex(l); m != nil && file != "" && (f == "" || m[2] < strings.Index(l, f)) {
			f = file
			n, _ = strconv.Atoi(l[m[2]:m[3]])
			rest = l
			if l[m[3]] == ' ' {
				rest = l[:m[2]] + l[m[3]:]
			}
		}
		// 呼び出し元の行は、関数の定義でなく呼び出しの行へ飛ぶ
		if m := reCallLine.FindStringSubmatch(rest); m != nil {
			switch {
			case f != "":
				n, _ = strconv.Atoi(m[1])
			case last != "":
				f = last
				n, _ = strconv.Atoi(m[1])
				rest = l
			}
		}
		if f != "" {
			last = f
		}
		if f == "" || n <= 0 {
			b.WriteString("# " + strings.TrimSpace(l) + "\n")
			continue
		}
		c := 1
		if col != nil {
			if x := col(f, n); x > 0 {
				c = x
			}
		}
		rest = strings.Join(strings.Fields(rest), " ")
		b.WriteString(f + ":" + strconv.Itoa(n) + ":" + strconv.Itoa(c) + ": " + rest + "\n")
	}
	return b.String()
}
