package engine

import (
	"context"
	"strconv"
)

// raises の並びの問い（場面の書き方は stack_test.go の extraScenarioCases と同じ）。
//
//	// want raises-first NAME DEPTH = func  最初に出るエラーの所の関数
func init() {
	extraScenarioCases["raises-first"] = func(e *Engine, c scenarioCase) (string, error) {
		d, _ := strconv.Atoi(c.args[1])
		r, err := e.Raises(context.Background(), RaisesOptions{Word: c.args[0], Depth: d})
		if err != nil {
			return "", err
		}
		if len(r.Groups) == 0 || len(r.Groups[0].Sites) == 0 {
			return "none", nil
		}
		return r.Groups[0].Sites[0].Func, nil
	}
}
