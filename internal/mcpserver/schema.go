package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Taka-S-dev/ctrail/internal/engine"
)

// ツールの入力の形（JSON Schema）は、入力の構造体から自前で組む。SDK の推論は説明しか
// 付けられず、選べる値（enum）や範囲（minimum/maximum）、既定（default）を書けない。
// 範囲の外の値を黙って丸めたり、知らない値で空の答えを返したりしないよう、ここで書いて
// SDK に検める（間違いはツールを呼ぶ前に断られる）。

// argRule は1つの引数の決まり。
type argRule struct {
	enum     []string
	min, max *int
	def      any
	maxItems int
	// quiet は既定を一覧に書かない（36 のツールに同じ既定を書くと一覧が膨らむので、
	// instructions に1度だけ書く）。既定は middleware が入れる
	quiet bool
}

func num(n int) *int { return &n }

// rng は min..max、既定 def の整数。
func rng(min, max int, def any) argRule {
	r := argRule{min: num(min), def: def}
	if max > 0 {
		r.max = num(max)
	}
	return r
}

func oneOf(vs ...string) argRule { return argRule{enum: vs} }

// symKinds は sym の kind に渡せる値（ctags の種類を読み替えた名前）。
var symKinds = []string{"func", "define", "typedef", "struct", "union", "enum", "enum_member", "member", "var", "class", "namespace"}

// refGroups は refs の group に渡せる値（1段か2段）。
var refGroups = func() []string {
	one := []string{"value", "func", "file"}
	out := append([]string{}, one...)
	for _, a := range one {
		for _, b := range one {
			if a != b {
				out = append(out, a+","+b)
			}
		}
	}
	return out
}()

// commonRules はどのツールでも同じ名前の引数の決まり。
var commonRules = map[string]argRule{
	"max_chars": {def: mcpMaxChars, quiet: true},
	"format":    oneOf("text", "dot", "mermaid"),
	"line":      {min: num(1)},
	"end_line":  {min: num(1)},
	"arg":       {min: num(1)},
	"offset":    {min: num(0)},
	"preview":   {min: num(0)},
}

// toolRules はツールごとの決まり（commonRules より先に見る）。
var toolRules = map[string]map[string]argRule{
	"index":       {"only": oneOf("gtags", "ctags", "structure")},
	"sym":         {"kind": oneOf(symKinds...), "limit": rng(1, 200, 50)},
	"search":      {"context": rng(0, 8, nil), "limit": rng(0, 0, 100), "encoding": oneOf("sjis", "euc-jp", "utf-16le", "utf-16be"), "group": oneOf("func", "file", "dir")},
	"refs":        {"group": oneOf(refGroups...), "sample": rng(0, 2, 1), "limit": rng(1, 0, 100)},
	"callers":     {"depth": rng(1, 5, 1), "group": oneOf("func", "file", "dir")},
	"callees":     {"depth": rng(1, 5, 1)},
	"path":        {"depth": rng(1, 10, 4), "max": rng(1, 10, 3)},
	"impact":      {"depth": rng(1, 6, 3), "limit": rng(1, 0, 200)},
	"impact_diff": {"depth": rng(1, 6, 3)},
	"raises":      {"depth": rng(1, 5, 2), "level": oneOf(engine.RaiseLevels...)},
	"read":        {"start": {min: num(1)}, "end": {min: num(1)}},
	"context":     {"words": {maxItems: 5}},
	"stack":       {"order": oneOf("inner", "outer")},
	"logsite":     {"limit": rng(1, 50, 10), "group": oneOf("dir", "file", "func")},
	"message":     {"limit": rng(1, 0, 100)},
	"members":     {"abi": oneOf("lp64", "ilp32", "llp64")},
	"includes":    {"depth": rng(1, 6, 1)},
	"includers":   {"depth": rng(0, 30, nil)},
	"expand":      {"depth": rng(0, 0, nil)},
	"value":       {"limit": rng(1, 0, 100)},
	"hubs":        {"top": rng(1, 0, 20)},
	"structure":   {"top": {min: num(1)}, "depth": rng(0, 20, nil)},
}

// argSchema は1つの引数の形。tools/list に出す JSON と、引数の読み替え・誤りの文に使う。
type argSchema struct {
	Name     string
	Type     string // "string" / "integer" / "boolean" / "array" / "object"
	Items    string // array の要素の型
	Desc     string
	Required bool
	Rule     argRule
}

// toolSchema は1つのツールの引数の形（書いた順）。
type toolSchema struct {
	Args []argSchema
}

func (t *toolSchema) arg(name string) *argSchema {
	for i := range t.Args {
		if t.Args[i].Name == name {
			return &t.Args[i]
		}
	}
	return nil
}

// names は引数の名前を書いた順に返す。
func (t *toolSchema) names() []string {
	out := make([]string, len(t.Args))
	for i, a := range t.Args {
		out[i] = a.Name
	}
	return out
}

// schemaOf は入力の構造体 T の引数の形を組む。埋め込んだ構造体は展開する
// （encoding/json と同じ）。json タグに omitempty の無い引数は必須。
func schemaOf[T any](tool string) *toolSchema {
	ts := &toolSchema{}
	walkFields(reflect.TypeFor[T](), tool, ts)
	return ts
}

func walkFields(rt reflect.Type, tool string, ts *toolSchema) {
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			walkFields(f.Type, tool, ts)
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		a := argSchema{Name: name, Desc: f.Tag.Get("jsonschema"), Required: !strings.Contains(opts, "omitempty")}
		t := f.Type
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		a.Type = jsonType(t)
		if t.Kind() == reflect.Slice {
			a.Items = jsonType(t.Elem())
		}
		if r, ok := toolRules[tool][name]; ok {
			a.Rule = r
		} else if r, ok := commonRules[name]; ok {
			a.Rule = r
		}
		ts.Args = append(ts.Args, a)
	}
}

func jsonType(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int64, reflect.Int32:
		return "integer"
	case reflect.String:
		return "string"
	case reflect.Slice:
		return "array"
	case reflect.Map:
		return "object"
	}
	panic("mcpserver: no JSON type for " + t.String())
}

// json は tools/list に出す形。引数は書いた順に並べる（大事なものを先に書いてある）。
func (t *toolSchema) json() json.RawMessage {
	var b bytes.Buffer
	b.WriteString(`{"type":"object","properties":{`)
	var req []string
	for i, a := range t.Args {
		if i > 0 {
			b.WriteByte(',')
		}
		p := map[string]any{"type": a.Type}
		if a.Desc != "" {
			p["description"] = a.Desc
		}
		if a.Type == "array" {
			items := map[string]any{"type": a.Items}
			if len(a.Rule.enum) > 0 {
				items["enum"] = a.Rule.enum
			}
			p["items"] = items
			if a.Rule.maxItems > 0 {
				p["maxItems"] = a.Rule.maxItems
			}
		} else if len(a.Rule.enum) > 0 {
			p["enum"] = a.Rule.enum
		}
		if a.Type == "object" {
			p["additionalProperties"] = map[string]any{"type": "string"}
		}
		if a.Rule.min != nil {
			p["minimum"] = *a.Rule.min
		}
		if a.Rule.max != nil {
			p["maximum"] = *a.Rule.max
		}
		if a.Rule.def != nil && !a.Rule.quiet {
			p["default"] = a.Rule.def
		}
		writeKey(&b, a.Name)
		writeOrdered(&b, p)
		if a.Required {
			req = append(req, a.Name)
		}
	}
	b.WriteString(`}`)
	if len(req) > 0 {
		b.WriteString(`,"required":`)
		r, _ := json.Marshal(req)
		b.Write(r)
	}
	b.WriteString(`,"additionalProperties":false}`)
	return json.RawMessage(b.Bytes())
}

func writeKey(b *bytes.Buffer, k string) {
	kb, _ := json.Marshal(k)
	b.Write(kb)
	b.WriteByte(':')
}

// writeOrdered は p を、type と description を先に、残りを名前順に書く（読みやすさのため）。
func writeOrdered(b *bytes.Buffer, p map[string]any) {
	keys := make([]string, 0, len(p))
	for k := range p {
		if k != "type" && k != "description" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	keys = append([]string{"type", "description"}, keys...)
	b.WriteByte('{')
	first := true
	for _, k := range keys {
		v, ok := p[k]
		if !ok {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		writeKey(b, k)
		var vb bytes.Buffer
		enc := json.NewEncoder(&vb)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(v)
		b.Write(bytes.TrimRight(vb.Bytes(), "\n"))
	}
	b.WriteByte('}')
}

// usage は誤りの文に添える引数の一覧（名前と型、必須の印、選べる値）。
func (t *toolSchema) usage() string {
	var parts []string
	for _, a := range t.Args {
		s := a.Name + " (" + a.Type
		if a.Type == "array" {
			s = a.Name + " (array of " + a.Items
		}
		if a.Required {
			s += ", required"
		}
		if len(a.Rule.enum) > 0 && len(a.Rule.enum) <= 12 {
			s += ": " + strings.Join(a.Rule.enum, "|")
		}
		if a.Rule.min != nil && a.Rule.max != nil {
			s += fmt.Sprintf(" %d-%d", *a.Rule.min, *a.Rule.max)
		}
		parts = append(parts, s+")")
	}
	return strings.Join(parts, ", ")
}

// registry は登録したツールの引数の形。middleware が引数を読み替え、誤りを説明するのに使う。
type registry struct {
	tools map[string]*toolSchema
}

func newRegistry() *registry { return &registry{tools: map[string]*toolSchema{}} }

// addTool は mcp.AddTool と同じだが、入力の形を schemaOf で組んで付け、控えておく。
func addTool[In any](s *mcp.Server, reg *registry, t *mcp.Tool, h func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, any, error)) {
	ts := schemaOf[In](t.Name)
	reg.tools[t.Name] = ts
	t.InputSchema = ts.json()
	mcp.AddTool(s, t, h)
}
