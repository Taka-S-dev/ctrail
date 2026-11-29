package search

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// FuncPtrVar は関数の外で宣言した関数ポインタの変数 1 つ（postgres の `ExecutorRun_hook`、
// `static void (*cancel_callback)(void)`）。プラグインや初期化の処理が関数を入れ、本体が
// その変数を通して呼ぶ（フック）。
type FuncPtrVar struct {
	Name   string
	File   string // 絶対パス
	Line   int
	Type   string // 型（typedef の名前か `void (*)(int)`）
	Static bool   // ファイルの中だけで見える
}

// reFnPtrType は tags の typeref が関数ポインタそのもの（`void (*)(int)`、
// `int (* const)(int)`、`void (* late_time_init)(void)`）。配列（`(* [2])`）は表なので外す。
var reFnPtrType = regexp.MustCompile(`\(\s*\*[^()\[\]]*\)\s*\(`)

// reFnPtrTypeName は typeref の `(* NAME)` の NAME。属性のマクロ（`void (*__initdata x)(void)`）
// を ctags が名前と読み違えたとき、本当の名前はこちらにある。
var reFnPtrTypeName = regexp.MustCompile(`\(\s*\*\s*([A-Za-z_]\w*)\s*\)`)

// CtagsFuncPtrVars は tags を 1 回なめて、関数ポインタの変数を集める。型が関数ポインタの
// typedef（`typedef void (*hook_type)(int);` の hook_type）か、関数の型の typedef への
// ポインタ（`hook_fn *hook`）か、宣言に `(*name)(...)` と書いたもの。keep は
// ファイル（絶対パス）を残すかどうか（範囲で絞る）。
func CtagsFuncPtrVars(dir string, keep func(file string) bool) ([]FuncPtrVar, error) {
	f, err := os.Open(filepath.Join(dir, "tags"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	type rawVar struct {
		name, file, typ string
		line            int
		static          bool
	}
	ptrTypedefs := map[string]bool{}  // 関数ポインタの typedef
	funcTypedefs := map[string]bool{} // 関数の型の typedef（`typedef int hook_fn(int);`）
	var vars []rawVar
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 256*1024), 256*1024)
	for sc.Scan() {
		b := sc.Bytes()
		if len(b) == 0 || b[0] == '!' {
			continue
		}
		tab := bytes.IndexByte(b, '\t')
		ext := bytes.LastIndex(b, []byte(";\"\t"))
		if tab <= 0 || ext < 0 {
			continue
		}
		fields := b[ext+3:]
		if len(fields) < 2 || fields[1] != '\t' || (fields[0] != 't' && fields[0] != 'v') {
			continue
		}
		ti := bytes.Index(fields, []byte("\ttyperef:typename:"))
		if ti < 0 {
			continue
		}
		typ := fields[ti+len("\ttyperef:typename:"):]
		if j := bytes.IndexByte(typ, '\t'); j >= 0 {
			typ = typ[:j]
		}
		name := string(b[:tab])
		if fields[0] == 't' {
			switch {
			case reFnPtrType.Match(typ):
				ptrTypedefs[name] = true
			case bytes.IndexByte(typ, '(') >= 0 && !bytes.Contains(typ, []byte("(*")) && !bytes.Contains(typ, []byte("[")):
				funcTypedefs[name] = true
			}
			continue
		}
		rest := b[tab+1 : ext]
		tab2 := bytes.IndexByte(rest, '\t')
		if tab2 < 0 {
			continue
		}
		rv := rawVar{name: name, file: string(rest[:tab2]), typ: string(typ)}
		for _, ef := range strings.Split(string(fields), "\t") {
			if v, ok := strings.CutPrefix(ef, "line:"); ok {
				rv.line, _ = strconv.Atoi(v)
			} else if ef == "file:" {
				rv.static = true
			}
		}
		if rv.line > 0 {
			vars = append(vars, rv)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	memo := dirVerdicts{}
	var out []FuncPtrVar
	for _, v := range vars {
		typ := v.typ
		name := v.name
		switch {
		case reFnPtrType.MatchString(typ):
			// `(* const)`、`(*volatile p)` の const / volatile は名前ではない
			if m := reFnPtrTypeName.FindStringSubmatch(typ); m != nil && m[1] != "const" && m[1] != "volatile" && m[1] != "restrict" {
				name = m[1]
				typ = strings.Replace(typ, m[0], "(*)", 1)
			}
		default:
			base := strings.TrimSpace(typ)
			for _, q := range []string{"const ", "volatile ", "static "} {
				base = strings.TrimPrefix(base, q)
			}
			base = strings.TrimSpace(strings.TrimSuffix(base, " const"))
			if strings.HasSuffix(base, "*") && funcTypedefs[strings.TrimSpace(strings.TrimSuffix(base, "*"))] {
				break
			}
			if !ptrTypedefs[base] {
				continue
			}
		}
		if !ctagsIsCFile(v.file) {
			continue
		}
		abs, ok := tagsFilePath(dir, strings.TrimPrefix(filepath.ToSlash(v.file), "./"))
		if !ok || !indexedFileInTreeMemo(dir, abs, memo) || IsExcluded(abs) {
			continue
		}
		if keep != nil && !keep(abs) {
			continue
		}
		out = append(out, FuncPtrVar{Name: name, File: abs, Line: v.line, Type: strings.Join(strings.Fields(typ), " "), Static: v.static})
	}
	return out, nil
}
