package render

import (
	"regexp"
	"strconv"
)

// 切った知らせ（"... output cut at N characters"、グラフの "cut at N characters: kept"、
// "JSON cut at N characters"、"JSON could not be cut to N characters"、JSON の
// "output_cut": {"max_chars": N}）の N。
var (
	reCutNote   = regexp.MustCompile(`(\bcut (?:at|to) )(\d+)( characters\b)`)
	reCutMaxKey = regexp.MustCompile(`("` + JSONCutKey + `":\s*\{\s*"max_chars":\s*)(\d+)`)
)

// ReportLimit は答え s の切った知らせの文字数を、利用者が決めた上限 limit にする。
// 呼ぶ側は、注意の行や読み替えの分を先に引いた予算で切ることがある。その予算を上限として
// 見せると、それをもとに上限を上げる利用者を誤らせる。limit が 0 以下なら何もしない。
func ReportLimit(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	n := strconv.Itoa(limit)
	s = reCutNote.ReplaceAllString(s, "${1}"+n+"${3}")
	return reCutMaxKey.ReplaceAllString(s, "${1}"+n)
}
