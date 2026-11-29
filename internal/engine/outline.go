package engine

import (
	"bufio"
	"bytes"
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/proc"
)

// ファイルの見取り図のうち、関数以外（マクロ、struct・union・enum、typedef、関数の外の
// 変数、プロトタイプ）。ツリー全体の tags は名前順で、1 つのファイルの分を集めるには
// 全部を読むことになる（Linux で 80MB）ので、そのファイルだけに ctags を掛ける。

// OutlineItem は関数以外の定義1つ。
type OutlineItem struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Line int    `json:"line"`
	Type string `json:"type,omitempty"` // 変数の型、typedef の元の型
}

var outlineKinds = map[string]string{
	"macro": "macro", "struct": "struct", "union": "union", "enum": "enum", "typedef": "typedef",
	"variable": "variable", "externvar": "extern", "prototype": "prototype", "class": "class",
	"namespace": "namespace",
}

// outlineOthers は file の関数以外の定義を、種類、行の順で返す。ctags が無ければ nil。
func outlineOthers(ctx context.Context, abs string) []OutlineItem {
	bin, universal, ok := findCtagsBin()
	if !ok || !universal {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := proc.CommandContext(ctx, bin, "-x", "--c-kinds=+px", "--c++-kinds=+px",
		"--_xformat=%N\t%K\t%n\t%{typeref}", abs)
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Run() != nil {
		return nil
	}
	var items []OutlineItem
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) < 3 {
			continue
		}
		kind, ok := outlineKinds[f[1]]
		if !ok {
			continue
		}
		line, _ := strconv.Atoi(f[2])
		it := OutlineItem{Name: anonName(f[0]), Kind: kind, Line: line}
		if len(f) > 3 && f[3] != "-" {
			t := f[3]
			for _, p := range []string{"typename:", "struct:", "union:", "enum:"} {
				if strings.HasPrefix(t, p) {
					t = strings.TrimSuffix(p, ":") + " " + anonName(strings.TrimPrefix(t, p))
					if p == "typename:" {
						t = strings.TrimPrefix(t, "typename ")
					}
					break
				}
			}
			it.Type = t
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return kindOrder(items[i].Kind) < kindOrder(items[j].Kind)
		}
		return items[i].Line < items[j].Line
	})
	return items
}

func kindOrder(k string) int {
	for i, x := range []string{"struct", "union", "enum", "typedef", "class", "namespace", "macro", "variable", "extern", "prototype"} {
		if x == k {
			return i
		}
	}
	return 99
}

// anonName は ctags が名前の無い struct や enum に付ける仮の名前（__anon...）を読める形にする。
func anonName(n string) string {
	if strings.HasPrefix(n, "__anon") {
		return "(anonymous)"
	}
	return n
}
