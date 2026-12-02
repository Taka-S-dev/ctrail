package engine

import (
	"context"
	"strconv"
	"strings"
)

// 経路の端と深さの問い（場面の書き方は stack_test.go の extraScenarioCases と同じ）。
//
//	// want path-searched FROM TO = 0|searched  探した関数の数が 0（索引に無い端で探さなかった）か
//	// want path-capped FROM TO DEPTH = capped|-  --depth が上限を超えたと言い添えたか
func init() {
	extraScenarioCases["path-searched"] = func(e *Engine, c scenarioCase) (string, error) {
		r, err := e.Path(context.Background(), c.args[0], c.args[1], 0, "")
		if err != nil {
			return "", err
		}
		if r.Visited == 0 && strings.Contains(r.Hint, "nothing was searched") {
			return "0", nil
		}
		return "searched", nil
	}
	extraScenarioCases["path-capped"] = func(e *Engine, c scenarioCase) (string, error) {
		d, _ := strconv.Atoi(c.args[2])
		r, err := e.Path(context.Background(), c.args[0], c.args[1], d, "")
		if err != nil {
			return "", err
		}
		if strings.Contains(r.Hint, "above the limit") {
			return "capped", nil
		}
		return "-", nil
	}
}
