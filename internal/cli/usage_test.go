package cli

import (
	"bytes"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// 使い方の 1 行目（usage: ctrail CMD ...）に書いたフラグと、そのコマンドのフラグの一覧
// （flags:）は一致する。共通のフラグとビルドの設定のフラグは一覧の別の節なので数えない
func TestUsageLineMatchesFlags(t *testing.T) {
	// 使い方の行にだけ書く形（フラグではなく、コマンドが自分で読む）
	notFlags := map[string]bool{"macro --expand": true}
	reFlag := regexp.MustCompile(`--[a-z][a-z-]*`)
	for _, cmd := range commands {
		if cmd.name == "mcp" || cmd.name == "version" {
			continue
		}
		var out, errb bytes.Buffer
		if rc := Main([]string{cmd.name, "-h"}, &out, &errb); rc != 0 {
			t.Errorf("%s -h: rc=%d %s", cmd.name, rc, errb.String())
			continue
		}
		lines := strings.Split(out.String(), "\n")
		inUsage := map[string]bool{}
		for _, f := range reFlag.FindAllString(lines[0], -1) {
			if !notFlags[cmd.name+" "+f] {
				inUsage[f] = true
			}
		}
		listed := map[string]bool{}
		own := false
		for _, l := range lines[1:] {
			switch {
			case l == "flags:":
				own = true
			case strings.HasSuffix(l, ":") && !strings.HasPrefix(l, " "):
				own = false
			case own && strings.HasPrefix(l, "  --"):
				listed[reFlag.FindString(l)] = true
			}
		}
		var missing, extra []string
		for f := range listed {
			if !inUsage[f] {
				missing = append(missing, f)
			}
		}
		for f := range inUsage {
			if !listed[f] {
				extra = append(extra, f)
			}
		}
		sort.Strings(missing)
		sort.Strings(extra)
		if len(missing) > 0 || len(extra) > 0 {
			t.Errorf("%s: usage line omits %v; names %v that are not its flags\n%s", cmd.name, missing, extra, lines[0])
		}
	}
}
