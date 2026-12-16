package engine

import (
	"strings"
	"testing"
)

func rowsOf(src string) [][]string {
	var out [][]string
	for _, r := range initializerRows(strings.Split(src, "\n"), 1) {
		var row []string
		for _, e := range r {
			row = append(row, e.text)
		}
		out = append(out, row)
	}
	return out
}

func TestInitializerRows(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want [][]string
	}{
		{
			name: "one table over several lines, with comments and a string holding commas",
			src: "static const BIO_METHOD m = {\n    BIO_TYPE_FILE,\n    \"FILE, pointer\", /* name */\n" +
				"    // write\n    file_write,\n    NULL,\n};\n",
			want: [][]string{{"BIO_TYPE_FILE", `"FILE, pointer"`, "file_write", "NULL"}},
		},
		{
			name: "an array of tables",
			src:  "static const OPS ops[] = {\n    { \"a\", do_a },\n    { \"b\", do_b },\n};\n",
			want: [][]string{{`"a"`, "do_a"}, {`"b"`, "do_b"}},
		},
		{
			name: "nested parentheses stay in one element",
			src:  "T t = { f(1, 2), (cb_t)g, &h };\n",
			want: [][]string{{"f(1, 2)", "(cb_t)g", "&h"}},
		},
		{
			name: "a table inside a macro body, continued with backslashes",
			src:  "#define IMPL(n) static const M n##_data = { \\\n    1, \\\n    n##_read, \\\n }\n",
			want: [][]string{{"1", "n##_read"}},
		},
		{
			name: "designated initializers are left to the by-name reader",
			src:  "static struct ops o = {\n    .read = r,\n};\n",
			want: nil,
		},
		{
			name: "#if 0 with a comment and #if (0) are dead; a nested #if inside stays dead",
			src: "static const M m = {\n    a,\n#if 0 /* old */\n    old_b,\n#if X\n    old_c,\n#else\n    old_d,\n#endif\n#else\n    b,\n#endif\n" +
				"#if (0)\n    old_e,\n#else\n    c,\n#endif\n};\n",
			want: [][]string{{"a", "b", "c"}},
		},
		{
			name: "a call is not an initializer list",
			src:  "struct ops *o = make_ops(1, 2);\n",
			want: nil,
		},
	}
	for _, c := range cases {
		got := rowsOf(c.src)
		if strings.Join(flat(got), "|") != strings.Join(flat(c.want), "|") || len(got) != len(c.want) {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
	}
}

func TestInitializerRowsKeepLines(t *testing.T) {
	rows := initializerRows(strings.Split("T t = {\n  a,\n\n  b,\n};\n", "\n"), 1)
	if len(rows) != 1 || len(rows[0]) != 2 || rows[0][0].line != 2 || rows[0][1].line != 4 {
		t.Fatalf("want a at line 2 and b at line 4, got %+v", rows)
	}
}

func flat(rs [][]string) []string {
	var out []string
	for _, r := range rs {
		out = append(out, strings.Join(r, ","))
	}
	return out
}

func TestSplitChain(t *testing.T) {
	for in, want := range map[string]string{
		"s->method":         "s method",
		"file . f_op":       "file f_op",
		"(*p)->ops":         "p ops",
		"a[0]->b":           "a b",
		"c->t[i[0]].m":      "c t m",
		"get()->x":          "",
		"ctx->cipher->init": "ctx cipher init",
	} {
		if got := strings.Join(splitChain(in), " "); got != want {
			t.Errorf("splitChain(%q) = %q, want %q", in, got, want)
		}
	}
}
