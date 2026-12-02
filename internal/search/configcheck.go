package search

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
)

// configcheck.go は .ctrail/config.json を確かめる。設定は使う所ごとに読む（除外、ビルドの
// 設定、ロックの表、-I の順、進み具合の窓）が、どこも知らない鍵や型の違う値を黙って捨てる。
// ここで 1 か所で読み、何が効いていないかを言葉にする（打ち間違いの "exlude" で除外が
// 効かないまま答えると、除外したはずのものが答えに混ざる）。

// configKeys は config.json の上の段の鍵と、その値の形。
var configKeys = map[string]string{
	"exclude":         "a list of strings",
	"profile":         `an object with "define", "undef" and "config" lists`,
	"include":         "a list of strings",
	"locks":           `a list of objects with "func" and "op"`,
	"progress_window": "true or false",
}

var profileKeys = []string{"define", "undef", "config"}

var lockKeys = []string{"func", "op", "class", "arg", "success"}

// LockOps は "locks" の "op" に書ける値。
var LockOps = []string{"acquire", "lock", "release", "unlock", "try", "trylock", "release-all"}

// CheckConfig は root の .ctrail/config.json の問題を、1 つずつ人の読める文で返す。
// ファイルが無ければ nil。
func CheckConfig(root string) []string {
	path := stateFile(root, "config.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	const name = ".ctrail/config.json"
	if err != nil {
		return []string{name + ": " + err.Error()}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return []string{name + ": " + JSONError(data, err)}
	}
	var out []string
	keys := make([]string, 0, len(top))
	for k := range top {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var known []string
	for k := range configKeys {
		known = append(known, k)
	}
	for _, k := range keys {
		v := top[k]
		want, ok := configKeys[k]
		if !ok {
			msg := fmt.Sprintf("%s: unknown key %q is ignored", name, k)
			if s := closestWord(k, known); s != "" {
				msg += fmt.Sprintf(" (did you mean %q?)", s)
			}
			out = append(out, msg)
			continue
		}
		bad := func(detail string) {
			out = append(out, fmt.Sprintf("%s: %q must be %s%s; it is ignored", name, k, want, detail))
		}
		switch k {
		case "exclude", "include":
			var xs []string
			if json.Unmarshal(v, &xs) != nil {
				bad(", not " + jsonKind(v))
			}
		case "progress_window":
			var b bool
			if json.Unmarshal(v, &b) != nil {
				if val, ok := ConfigBool(v); ok {
					out = append(out, fmt.Sprintf("%s: %q should be true or false without quotes; %s is read as %v", name, k, string(v), val))
				} else {
					bad(", not " + string(v))
				}
			}
		case "profile":
			var p map[string]json.RawMessage
			if json.Unmarshal(v, &p) != nil {
				bad(", not " + jsonKind(v))
				break
			}
			for pk, pv := range p {
				if !contains(profileKeys, pk) {
					msg := fmt.Sprintf("%s: unknown key %q in \"profile\" is ignored", name, pk)
					if s := closestWord(pk, profileKeys); s != "" {
						msg += fmt.Sprintf(" (did you mean %q?)", s)
					}
					out = append(out, msg)
					continue
				}
				var xs []string
				if json.Unmarshal(pv, &xs) != nil {
					out = append(out, fmt.Sprintf("%s: \"profile\".%q must be a list of strings, not %s", name, pk, jsonKind(pv)))
				}
			}
		case "locks":
			var ls []map[string]json.RawMessage
			if json.Unmarshal(v, &ls) != nil {
				bad(", not " + jsonKind(v))
				break
			}
			for i, l := range ls {
				at := fmt.Sprintf("%s: \"locks\" entry %d", name, i+1)
				var fn, op string
				if json.Unmarshal(l["func"], &fn) != nil || fn == "" {
					out = append(out, at+` has no "func" (the function's name); it is ignored`)
				}
				// 木の中の設定の値なので、引用して書く（制御文字をそのまま端末に送らない）
				fn = strconv.Quote(fn)
				if err := json.Unmarshal(l["op"], &op); err != nil || !contains(LockOps, op) {
					msg := fmt.Sprintf("%s (%s): \"op\" must be one of %s, not %s; it is ignored", at, fn, strings.Join(LockOps, ", "), rawOrMissing(l["op"]))
					if s := closestWord(op, LockOps); op != "" && s != "" {
						msg += fmt.Sprintf(" (did you mean %q?)", s)
					}
					out = append(out, msg)
				}
				for lk := range l {
					if !contains(lockKeys, lk) {
						out = append(out, fmt.Sprintf("%s (%s): unknown key %q is ignored", at, fn, lk))
					}
				}
				if a, ok := l["arg"]; ok {
					var n int
					if json.Unmarshal(a, &n) != nil {
						out = append(out, fmt.Sprintf("%s (%s): \"arg\" must be a number, not %s; it is ignored", at, fn, string(a)))
					}
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// ConfigBool は真偽の値を読む。JSON の true / false のほか、引用符の付いた "false" や
// "off"、"no"、"0"（と、その逆）も読む（環境変数と同じ書き方）。ok は読めたか。
func ConfigBool(v json.RawMessage) (val, ok bool) {
	var b bool
	if json.Unmarshal(v, &b) == nil {
		return b, true
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "on", "yes", "1":
		return true, true
	case "false", "off", "no", "0":
		return false, true
	}
	return false, false
}

// JSONError は JSON の読み違いを、行と桁を付けた文にする。
func JSONError(data []byte, err error) string {
	var se *json.SyntaxError
	if errors.As(err, &se) {
		line := 1 + bytes.Count(data[:se.Offset], []byte("\n"))
		col := int(se.Offset) - bytes.LastIndexByte(data[:se.Offset], '\n') - 1
		return fmt.Sprintf("not valid JSON at line %d, column %d: %v", line, col, err)
	}
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		if te.Field == "" {
			return "the top must be an object {...}, not a JSON " + te.Value
		}
		want := te.Type.String()
		if want == "[]string" {
			want = "a list of strings"
		}
		return fmt.Sprintf("%q has a JSON %s where %s is needed", te.Field, te.Value, want)
	}
	return "not valid JSON: " + err.Error()
}

func jsonKind(v json.RawMessage) string {
	t := bytes.TrimSpace(v)
	if len(t) == 0 {
		return "empty"
	}
	switch t[0] {
	case '"':
		return "a string"
	case '{':
		return "an object"
	case '[':
		return "a list of other things"
	case 't', 'f':
		return "true/false"
	case 'n':
		return "null"
	}
	return "a number"
}

func rawOrMissing(v json.RawMessage) string {
	if v == nil {
		return "missing"
	}
	return string(v)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// closestWord は打ち間違いに近い候補（編集距離 2 まで、長い語は 3 まで）。無ければ ""。
func closestWord(s string, cands []string) string {
	best, bestD := "", 0
	for _, c := range cands {
		d := levenshtein(strings.ToLower(s), strings.ToLower(c))
		if d > max(2, len(c)/4) {
			continue
		}
		if best == "" || d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}
