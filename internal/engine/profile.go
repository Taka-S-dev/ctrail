package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// ビルドの設定（profile）: このビルドで何が定義されるか。渡されると、一覧の行を囲む
// #if を評価し、偽と決まる行に「設定では切れている」と添える（only-built なら落とす）。
// 設定に書かれていない名前は分からないままにし、偽とはみなさない。
//
// 設定は問い合わせごとに ctx で渡す（MCP では 1 つの Engine を同時に使うので、
// Engine に持たせると問い合わせどうしで混ざる）。渡されなければ、ツリーの
// .ctrail/config.json の "profile" を使う。

// ProfileSpec は問い合わせに渡すビルドの設定の指定。
type ProfileSpec struct {
	Defines []string // NAME または NAME=VALUE
	Undefs  []string
	Configs []string // .config か #define の並んだヘッダー（root からの相対でもよい）
	// NoDefault は config.json の既定の設定を使わない
	NoDefault bool
	// OnlyBuilt は設定で切れている行を答えから落とす
	OnlyBuilt bool
}

func (s ProfileSpec) empty() bool {
	return len(s.Defines) == 0 && len(s.Undefs) == 0 && len(s.Configs) == 0
}

type profileKey struct{}

type profileCtx struct {
	p         *search.Profile // nil なら設定なし
	onlyBuilt bool
	dropped   *atomic.Int64 // 切れているとして落とした行の数
}

// configProfile は config.json に書く既定の設定。
type configProfile struct {
	Config []string `json:"config"`
	Define []string `json:"define"`
	Undef  []string `json:"undef"`
}

// defaultProfile は config.json の "profile" から作る設定（書かれていなければ nil）。
func (e *Engine) defaultProfile() (*search.Profile, error) {
	e.profOnce.Do(func() {
		p := search.NewProfile()
		// compile_commands.json の -D / -U（どの項目にも同じ値で出てくるもの）を先に入れ、
		// config.json の "profile" で上書きできるようにする
		if o := search.IncludeOrderFor(e.Root); o.Err == "" && len(o.Defines)+len(o.Undefs) > 0 {
			n := p.AddFlags(o.Defines, o.Undefs, o.File)
			p.Sources = append(p.Sources, o.File+" ("+strconv.Itoa(n)+" -D/-U common to all "+strconv.Itoa(o.Entries)+" entries)")
		}
		var cfg struct {
			Profile *configProfile `json:"profile"`
		}
		if data, err := os.ReadFile(filepath.Join(search.StateDir(e.Root), "config.json")); err == nil {
			if err := json.Unmarshal(data, &cfg); err == nil && cfg.Profile != nil {
				e.profErr = e.addToProfile(p, ProfileSpec{Defines: cfg.Profile.Define, Undefs: cfg.Profile.Undef, Configs: cfg.Profile.Config})
				if e.profErr != nil {
					e.profErr = errors.New(".ctrail/config.json profile: " + e.profErr.Error())
					return
				}
				p.Sources = append([]string{"default from .ctrail/config.json"}, p.Sources...)
			}
		}
		if !p.Empty() {
			e.defProfile = p
		}
	})
	return e.defProfile, e.profErr
}

// addToProfile は設定ファイル、--define、--undef の順に足す（後のものが勝つ）。
func (e *Engine) addToProfile(p *search.Profile, s ProfileSpec) error {
	for _, f := range s.Configs {
		if strings.TrimSpace(f) == "" {
			continue
		}
		abs, name := e.configPath(f)
		if err := p.LoadConfigFile(abs, name); err != nil {
			if os.IsNotExist(err) && !filepath.IsAbs(f) {
				return errors.New("config file " + f + " not found in the current directory or under the root " + filepath.ToSlash(e.Root))
			}
			return err
		}
	}
	for _, d := range s.Defines {
		name, val, err := search.ParseDefineArg(d)
		if err != nil {
			return err
		}
		if strings.HasPrefix(name, "CONFIG_") && (val == "y" || val == "m" || val == "n") {
			// .config と同じに読む（m は CONFIG_X_MODULE が 1 で、CONFIG_X は定義されない）
			p.KconfigValue(name, val)
			continue
		}
		p.Define(name, val)
	}
	for _, u := range s.Undefs {
		name, _, err := search.ParseDefineArg(u)
		if err != nil {
			return err
		}
		p.Undef(name)
	}
	if n := len(s.Defines) + len(s.Undefs); n > 0 {
		p.Sources = append(p.Sources, strconv.Itoa(n)+" names from --define/--undef")
	}
	return nil
}

// configPath は --config に渡された道を決める。相対の道は、今のディレクトリにあれば
// それを、無ければ root からの道として読む（どちらも人が渡しそうな形）。name は答えに
// 出す名前で、今のディレクトリから読んだときはそう添える。
func (e *Engine) configPath(f string) (abs, name string) {
	if !filepath.IsAbs(f) {
		if cwd, err := filepath.Abs(f); err == nil {
			if fi, err := os.Stat(cwd); err == nil && !fi.IsDir() {
				rootAbs := e.Abs(f)
				if search.SamePath(cwd, rootAbs) {
					return rootAbs, e.Rel(rootAbs)
				}
				if _, err := os.Stat(rootAbs); err == nil {
					return cwd, filepath.ToSlash(cwd) + " (from the current directory; " + e.Rel(rootAbs) + " under the root also exists)"
				}
				return cwd, filepath.ToSlash(cwd) + " (from the current directory)"
			}
		}
	}
	abs = e.Abs(f)
	return abs, e.Rel(abs)
}

// WithProfile は問い合わせに使う設定を ctx に入れる。既定の設定（config.json）に
// spec を足したもの。spec が空で既定も無ければ、設定なしのまま。
func (e *Engine) WithProfile(ctx context.Context, s ProfileSpec) (context.Context, error) {
	var base *search.Profile
	if !s.NoDefault {
		def, err := e.defaultProfile()
		if err != nil {
			return ctx, err
		}
		base = def
	}
	p := base
	if !s.empty() {
		if base != nil {
			p = base.Clone()
		} else {
			p = search.NewProfile()
		}
		if err := e.addToProfile(p, s); err != nil {
			return ctx, err
		}
	}
	if p != nil && p.Empty() {
		p = nil
	}
	return context.WithValue(ctx, profileKey{}, &profileCtx{p: p, onlyBuilt: s.OnlyBuilt, dropped: new(atomic.Int64)}), nil
}

// ActiveProfile は ctx の設定（渡されていなければ既定の設定）。無ければ nil。
func (e *Engine) ActiveProfile(ctx context.Context) *search.Profile {
	if pc, ok := ctx.Value(profileKey{}).(*profileCtx); ok {
		return pc.p
	}
	p, _ := e.defaultProfile()
	return p
}

func profileState(ctx context.Context) *profileCtx {
	pc, _ := ctx.Value(profileKey{}).(*profileCtx)
	return pc
}

// onlyBuilt は、設定で切れている行を落とすか（設定があるときだけ）。
func (e *Engine) onlyBuilt(ctx context.Context) bool {
	pc := profileState(ctx)
	return pc != nil && pc.onlyBuilt && pc.p != nil
}

// withOnlyBuilt は、設定があれば、切れている行を落とす ctx にする（path が使う）。
func (e *Engine) withOnlyBuilt(ctx context.Context) context.Context {
	p := e.ActiveProfile(ctx)
	if p == nil {
		return ctx
	}
	pc := &profileCtx{p: p, onlyBuilt: true, dropped: new(atomic.Int64)}
	if old := profileState(ctx); old != nil {
		pc.dropped = old.dropped
	}
	return context.WithValue(ctx, profileKey{}, pc)
}

// compiledOut は file の line 行が、設定では偽と決まる #if の中にあるか。
func (e *Engine) compiledOut(ctx context.Context, file string, line int) bool {
	p := e.ActiveProfile(ctx)
	if p == nil || file == "" || line < 1 {
		return false
	}
	a, err := e.builtAt(p, e.Abs(file), line)
	return err == nil && a.state == search.TriFalse
}

// fileGate は abs のファイルまるごとのビルドの条件（Kbuild の obj-$(CONFIG_X) など）。
// Kbuild のツリーでなければ nil。
func (e *Engine) fileGate(abs string) *search.FileGate {
	return search.KbuildFor(e.Root).Gate(abs)
}

// builtAnswer は行が設定でコンパイルされるかの答え（#if とファイルまるごとの条件を合わせたもの）。
type builtAnswer struct {
	state search.Tri
	by    []string // 決め手（分からないなら分からなかった名前）。Describe の形
	// gate はファイルまるごとの条件（条件のある段が無ければ nil）
	gate       *search.FileGate
	gateState  search.Tri
	gateFrames []search.Tri // gate の段ごとの値
}

// builtAt は abs の line 行が設定 p でコンパイルされるかを、行を囲む #if と、ファイルが
// ビルドされる条件（Kbuild）の両方で答える。どちらかが偽なら偽、どちらも真なら真。
func (e *Engine) builtAt(p *search.Profile, abs string, line int) (builtAnswer, error) {
	le, err := p.EvalLine(abs, line)
	if err != nil {
		return builtAnswer{}, err
	}
	a := builtAnswer{state: le.State}
	for _, n := range le.Names {
		a.by = append(a.by, p.Describe(n))
	}
	g := e.fileGate(abs)
	if g == nil || len(g.Frames) == 0 {
		return a, nil
	}
	gs, gby, frames := p.EvalGate(g)
	a.gate, a.gateState, a.gateFrames = g, gs, frames
	switch {
	case gs == a.state:
		a.by = append(a.by, gby...)
	case gs == search.TriFalse, a.state == search.TriTrue:
		// ファイルが切れている、または行は真でファイルが決まらない
		a.state, a.by = gs, gby
	}
	return a, nil
}

// gateNotes はファイルまるごとの条件のうち、真と決まらなかった段を行に添える形にする
// （"CONFIG_FS_VERITY (fs/ext4/Makefile:19)"）。
func gateNotes(a builtAnswer) []string {
	var out []string
	if a.gate == nil || a.gateState == search.TriTrue {
		return nil
	}
	for i, f := range a.gate.Frames {
		if i < len(a.gateFrames) && a.gateFrames[i] == search.TriTrue {
			continue
		}
		out = append(out, f.Cond+" ("+f.At+")")
	}
	return out
}

// countDropped は切れているとして落とした行を数える。
func countDropped(ctx context.Context, n int) {
	if pc := profileState(ctx); pc != nil && n > 0 {
		pc.dropped.Add(int64(n))
	}
}

// droppedBuilt は、この問い合わせで切れているとして落とした行の数。
func droppedBuilt(ctx context.Context) int {
	if pc := profileState(ctx); pc != nil {
		return int(pc.dropped.Load())
	}
	return 0
}

// dropCompiledOut は only-built のとき、設定で切れている呼び出しの行を落とす。
func (e *Engine) dropCompiledOut(ctx context.Context, sites []search.CallSite) []search.CallSite {
	if !e.onlyBuilt(ctx) {
		return sites
	}
	out := sites[:0:0]
	for _, s := range sites {
		// 関数ごとに 1 件へまとめた呼び出しは、ほかの行（More）も見る。最初の行が
		// 切れていても、残る行があればその行を代わりにする
		var lines []int
		for _, l := range append([]int{s.CallLine}, s.More...) {
			if !e.compiledOut(ctx, s.File, l) {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			countDropped(ctx, 1) // 数えるのは行（関数）ごと。まとめた呼び出しの数ではない
			continue
		}
		if lines[0] != s.CallLine {
			s.CallLine = lines[0]
			if src, err := search.CachedLines(s.File); err == nil && s.CallLine <= len(src) {
				s.Text = src[s.CallLine-1]
			}
		}
		s.More = lines[1:]
		if len(s.More) == 0 {
			s.More = nil
		}
		out = append(out, s)
	}
	return out
}

// builtNote は設定での評価を、行に添える形にする。
func builtNote(a builtAnswer) (string, []string) {
	switch a.state {
	case search.TriTrue:
		return "yes", a.by
	case search.TriFalse:
		return "no", a.by
	}
	return "unknown", a.by
}

// ProfileHint は only-built で落とした行の数を言う（落としていなければ空）。
func ProfileHint(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n) + " row(s) compiled out by the profile were left out (only-built)"
}
