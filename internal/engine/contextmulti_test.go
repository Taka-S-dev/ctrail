package engine

import (
	"context"
	"strings"
)

// extraScenarioCases の context-links:
//
//	// want context-links A B C = A>x>B C<B ctx:A
//
// 続く名前の間の経路（逆向きで見つかったら A<B で、B が A を呼ぶ。無ければ A/B）と、
// context を引けた関数。
func init() {
	extraScenarioCases["context-links"] = func(e *Engine, c scenarioCase) (string, error) {
		r, err := e.ContextMany(context.Background(), c.args)
		if err != nil {
			return "", err
		}
		var out []string
		for _, l := range r.Links {
			if !l.Path.Found {
				out = append(out, l.From+"/"+l.To)
				continue
			}
			var fs []string
			for _, s := range l.Path.Path {
				fs = append(fs, s.Func)
			}
			if l.Reversed {
				out = append(out, l.To+"<"+l.From)
				continue
			}
			out = append(out, strings.Join(fs, ">"))
		}
		for _, x := range r.Contexts {
			out = append(out, "ctx:"+x.Func)
		}
		return setString(out), nil
	}
}
