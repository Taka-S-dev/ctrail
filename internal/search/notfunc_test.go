package search

import "testing"

func TestNotFunctionUse(t *testing.T) {
	cases := []struct {
		line      string
		fileScope bool
		want      bool
	}{
		{"struct ext4_map_blocks map;", false, true},
		{"int n = sizeof(struct ext4_map_blocks);", false, true},
		{"struct ext4_map_blocks *map, int flags);", true, true},
		{"TP_PROTO(struct inode *inode, struct ext4_map_blocks *map),", true, true},
		{"union ext4_map_blocks u;", false, true},
		{"err = ext4_map_blocks(NULL, inode, &map, 0);", false, false},
		// 同じ行に関数の使用があれば外さない
		{"struct ext4_map_blocks m; ext4_map_blocks(NULL, i, &m, 0);", false, false},
		{"s->worker.ext4_map_blocks = 0;", false, true},
		{".ext4_map_blocks = f,", true, true},
		{".read = ext4_map_blocks,", true, false},
		{"bool ext4_map_blocks,", true, true},
		{"bool ext4_map_blocks,", false, false},
		{"#define X struct ext4_map_blocks", true, false},
		{"int y = 0;", false, false},
	}
	for _, c := range cases {
		if got := NotFunctionUse(c.line, "ext4_map_blocks", c.fileScope); got != c.want {
			t.Errorf("NotFunctionUse(%q, %v) = %v, want %v", c.line, c.fileScope, got, c.want)
		}
	}
}

// 関数の範囲の頭が #define の本体の { より前にあっても、本体の { は前処理の行の外で探す
func TestBodyOpenLine(t *testing.T) {
	code := []string{
		"FEATURE_A(x)",
		"#define FEATURE_FUNCS(ver) \\",
		"static inline int f##ver(int sb) \\",
		"{ \\",
		"\treturn sb; \\",
		"}",
		"FEATURE_FUNCS(2)",
		"static inline int has_compat(int sb)",
		"{",
		"\treturn sb;",
		"}",
	}
	if got := BodyOpenLine(code, 1, 11); got != 9 {
		t.Errorf("BodyOpenLine = %d, want 9", got)
	}
}
