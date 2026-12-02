package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"syscall"
	"time"
)

// addElapsedMS は、JSON のオブジェクトに "elapsed"（"1.569s" のような時間の文）があれば、
// 同じ時間をミリ秒の数で "elapsed_ms" として足す（足すだけで、ほかの欄は変えない）。
// コマンドごとに時間の書き方が違うと、読む側が比べられない。
func addElapsedMS(b []byte) []byte {
	body := bytes.TrimRight(b, " \t\r\n")
	if len(body) < 2 || body[0] != '{' || body[len(body)-1] != '}' || !bytes.Contains(body, []byte(`"elapsed"`)) {
		return b
	}
	var v struct {
		Elapsed   *string `json:"elapsed"`
		ElapsedMS *int64  `json:"elapsed_ms"`
	}
	if json.Unmarshal(body, &v) != nil || v.Elapsed == nil || v.ElapsedMS != nil {
		return b
	}
	d, err := time.ParseDuration(*v.Elapsed)
	if err != nil {
		return b
	}
	inner := bytes.TrimRight(body[:len(body)-1], " \t\r\n")
	var out bytes.Buffer
	out.Write(inner)
	out.WriteString(",\n  \"elapsed_ms\": " + strconv.FormatInt(d.Milliseconds(), 10) + "\n}")
	out.Write(b[len(body):])
	return out.Bytes()
}

// isBrokenPipe は、読む側が先に閉じたパイプへ書いた誤りか（`ctrail ... | head -1`）。
// 読む側が要らないと言っただけなので、失敗にしない。
func isBrokenPipe(err error) bool {
	if errors.Is(err, syscall.EPIPE) {
		return true
	}
	var errno syscall.Errno
	// Windows: ERROR_BROKEN_PIPE（109）、ERROR_NO_DATA（232、パイプを閉じている途中）
	return runtime.GOOS == "windows" && errors.As(err, &errno) && (errno == 109 || errno == 232)
}
