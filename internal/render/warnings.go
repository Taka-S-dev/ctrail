package render

import (
	"bytes"
	"encoding/json"
	"strings"
)

// 索引が古いなどの注意を、文章・JSON・グラフのどの形でも落とさずに運ぶ。
// 注意を答えの外（stderr や後ろの行）に足すだけだと、JSON とグラフを読む側には届かないか、
// グラフの構文を壊す。

// GraphComment は注意 w をグラフの形式のコメント行にする（描き方は変えない）。
// DOT は // の行、Mermaid は %% の行。w が空なら空。
func GraphComment(format, w string) string {
	if w == "" {
		return ""
	}
	mark := "// "
	if format == "mermaid" {
		mark = "%% "
	}
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(w, "\n"), "\n") {
		b.WriteString(mark + l + "\n")
	}
	return b.String()
}

// AddJSONWarnings は、字下げした JSON のオブジェクト b の最後に "warnings" の欄を足す。
// 配列など、オブジェクトでない値は変えずに返す（形を変えると読む側が壊れる）。
// ok は欄を足せたこと。
func AddJSONWarnings(b []byte, warnings []string) ([]byte, bool) {
	if len(warnings) == 0 {
		return b, true
	}
	body := bytes.TrimRight(b, " \t\r\n")
	if len(body) < 2 || body[0] != '{' || body[len(body)-1] != '}' {
		return b, false
	}
	var ws bytes.Buffer
	enc := json.NewEncoder(&ws)
	enc.SetEscapeHTML(false)
	enc.SetIndent("  ", "  ")
	if err := enc.Encode(warnings); err != nil {
		return b, false
	}
	inner := bytes.TrimRight(body[:len(body)-1], " \t\r\n")
	var out bytes.Buffer
	out.Write(inner)
	if inner[len(inner)-1] != '{' {
		out.WriteByte(',')
	}
	out.WriteString("\n  \"warnings\": ")
	out.Write(bytes.TrimRight(ws.Bytes(), "\n"))
	out.WriteString("\n}")
	out.Write(b[len(body):])
	return out.Bytes(), true
}
