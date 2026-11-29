package cli

import (
	"context"
	"strings"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// listFlag は何度でも渡せるフラグ（--define A --define B=2）。
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// profileFlags はビルドの設定（profile）を渡すフラグを足す。
func (c *call) profileFlags() *engine.ProfileSpec {
	s := c.markProfileFlags()
	c.fs.BoolVar(&s.OnlyBuilt, "only-built", false, "leave out rows the profile compiles out")
	return s
}

// markProfileFlags は、行に設定での答えを添えるだけのコマンド（行を落とさない）の
// ビルドの設定のフラグ。
func (c *call) markProfileFlags() *engine.ProfileSpec {
	s := &engine.ProfileSpec{}
	c.fs.Var((*listFlag)(&s.Defines), "define", "NAME[=VALUE] this build defines (repeatable); #if around each row is then evaluated, names not given stay unknown")
	c.fs.Var((*listFlag)(&s.Undefs), "undef", "NAME this build leaves undefined (repeatable)")
	c.fs.Var((*listFlag)(&s.Configs), "config", "a Linux .config or a header of #define lines (autoconf.h, pg_config.h); Kconfig select/depends on are not followed")
	c.fs.BoolVar(&s.NoDefault, "no-profile", false, "ignore the default profile in .ctrail/config.json")
	return s
}

// withProfile は c の設定を ctx に入れる。
func (c *call) withProfile(ctx context.Context, e *engine.Engine, s *engine.ProfileSpec) (context.Context, error) {
	return e.WithProfile(ctx, *s)
}
