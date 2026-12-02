package engine

import (
	"context"
	"strconv"
	"strings"
)

// typeof の型の問い。
//
//	// want typeof-type F:L EXPR = struct:NAME|TYPE  式の struct、struct でなければその型（空白は _）
func init() {
	extraScenarioCases["typeof-type"] = func(e *Engine, c scenarioCase) (string, error) {
		file, line, _ := strings.Cut(c.args[0], ":")
		n, _ := strconv.Atoi(line)
		r, err := e.TypeOf(context.Background(), file, n, c.args[1])
		if err != nil {
			return "", err
		}
		if r.Struct != "" {
			return "struct:" + r.Struct, nil
		}
		if r.Type == "" {
			return "none", nil
		}
		return strings.ReplaceAll(r.Type, " ", "_"), nil
	}
}
