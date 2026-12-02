package engine

import (
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
)

// 道具の Shift-JIS の警告は文字化けさせずに出す
func TestFirstLinesDecodesShiftJIS(t *testing.T) {
	sjis, err := japanese.ShiftJIS.NewEncoder().String("入力ファイルが 2 度指定されました。\nctags: cannot sort tag file\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := firstLines(sjis, 3); !strings.Contains(got, "入力ファイルが 2 度指定されました。") {
		t.Errorf("firstLines = %q", got)
	}
}
