package engine

import (
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// answerfresh.go は、答えが挙げたファイルのうち索引を作った後に変わったものを名前で言う。
// ツリー全体の「索引が古い」は、編集中の作業ツリーではほとんどいつも出るので読み飛ばされる。
// 答えに出たファイルだけを stat して、どれを読み直せばよいか（残りは今のままか）を言う。

const (
	// answerFileMax は 1 つの答えで確かめるファイルの数の上限（stat 1 回ずつ）
	answerFileMax = 2000
	// answerNameMax は注意に名前を並べるファイルの数
	answerNameMax = 5
)

// AnswerFreshness は答えに出たファイルの鮮度。
type AnswerFreshness struct {
	Files     int      `json:"files"`     // 確かめたファイルの数
	Changed   []string `json:"changed"`   // 索引を作った後に変わったファイル（新しい順）
	Unchecked int      `json:"unchecked"` // 上限を超えて確かめなかったファイルの数
}

// indexBuiltTime は、gtags と ctags の索引のうち古い方を作った時刻（どちらも無ければ零値）。
// それより後に変わったファイルは、どちらかの索引ではもう古い。
func (e *Engine) indexBuiltTime() time.Time {
	var t time.Time
	if g, ok := search.GtagsIndexTime(e.Root); ok {
		t = g
	}
	if c := search.IndexBuiltAt(e.Root, "tags"); !c.IsZero() && (t.IsZero() || c.Before(t)) {
		t = c
	}
	return t
}

// CheckAnswerFiles は答え v に出てくるファイル（File という名前の欄、json の "file"）を
// 集め、索引を作った後に変わったものを返す。索引が無いか、ファイルが 1 つも無ければ
// ok=false（何とも言えない）。
func (e *Engine) CheckAnswerFiles(v any) (AnswerFreshness, bool) {
	built := e.indexBuiltTime()
	if built.IsZero() {
		return AnswerFreshness{}, false
	}
	files := answerFiles(v)
	if len(files) == 0 {
		return AnswerFreshness{}, false
	}
	var out AnswerFreshness
	if len(files) > answerFileMax {
		out.Unchecked = len(files) - answerFileMax
		files = files[:answerFileMax]
	}
	type changed struct {
		file string
		at   time.Time
	}
	var ch []changed
	for _, f := range files {
		fi, err := os.Stat(e.Abs(f))
		if err != nil {
			// 消えたソース（索引にはまだある）も変わったものに数える。ソースでないものは
			// ファイルの名前ではないかもしれないので数えない
			if os.IsNotExist(err) && isCLike(f) {
				ch = append(ch, changed{file: f})
				out.Files++
			} else {
				out.Unchecked++
			}
			continue
		}
		out.Files++
		if fi.ModTime().After(built) {
			ch = append(ch, changed{file: f, at: fi.ModTime()})
		}
	}
	sort.SliceStable(ch, func(i, j int) bool { return ch[i].at.After(ch[j].at) })
	out.Changed = []string{}
	for _, c := range ch {
		out.Changed = append(out.Changed, c.file)
	}
	return out, out.Files > 0
}

// AnswerWarning は答え v に添える索引の注意。答えのファイルが索引の後に変わっていれば、
// それを名前で言う。ツリーのほかの所だけが変わっていれば、今までの注意に「答えのファイルは
// 変わっていない」と添える。答えのファイルが分からなければ今までの注意（StaleWarning）。
func (e *Engine) AnswerWarning(v any) string {
	stale := e.StaleWarning()
	af, ok := e.CheckAnswerFiles(v)
	if !ok {
		return stale
	}
	return answerWarningText(stale, af)
}

func answerWarningText(stale string, af AnswerFreshness) string {
	if len(af.Changed) == 0 {
		if stale == "" {
			return ""
		}
		note := fmt.Sprintf("the %d file(s) in this answer have not changed since then", af.Files)
		if af.Unchecked > 0 {
			note = fmt.Sprintf("the %d file(s) checked in this answer have not changed since then (%d not checked)", af.Files, af.Unchecked)
		}
		return stale + "; " + note
	}
	names := af.Changed
	more := ""
	if len(names) > answerNameMax {
		more = fmt.Sprintf(" and %d more", len(names)-answerNameMax)
		names = names[:answerNameMax]
	}
	rest := "; the other files in it are as indexed"
	if len(af.Changed) == af.Files {
		rest = ""
	}
	if af.Unchecked > 0 {
		rest += fmt.Sprintf(" (%d not checked)", af.Unchecked)
	}
	return fmt.Sprintf("warning: %d of the %d file(s) in this answer changed after the index was built: %s%s; lines there may be off and code added there may be missing%s; read them again, or update the index with `ctrail index --update`",
		len(af.Changed), af.Files, strings.Join(names, ", "), more, rest)
}

// answerFiles は v の中の File の欄（json の "file"）の値を、出てきた順に重ねずに集める。
func answerFiles(v any) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(rv reflect.Value, depth int)
	walk = func(rv reflect.Value, depth int) {
		if depth > 12 || len(out) > answerFileMax*2 {
			return
		}
		switch rv.Kind() {
		case reflect.Pointer, reflect.Interface:
			if !rv.IsNil() {
				walk(rv.Elem(), depth+1)
			}
		case reflect.Struct:
			t := rv.Type()
			for i := 0; i < rv.NumField(); i++ {
				sf := t.Field(i)
				if !sf.IsExported() {
					continue
				}
				fv := rv.Field(i)
				if fv.Kind() == reflect.String && isFileField(sf) {
					if f := fv.String(); f != "" && !seen[f] {
						seen[f] = true
						out = append(out, f)
					}
					continue
				}
				walk(fv, depth+1)
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < rv.Len(); i++ {
				walk(rv.Index(i), depth+1)
			}
		case reflect.Map:
			iter := rv.MapRange()
			for iter.Next() {
				walk(iter.Value(), depth+1)
			}
		}
	}
	walk(reflect.ValueOf(v), 0)
	return out
}

// isFileField は、ソースのファイルを指す欄か（File、json の "file"）。
func isFileField(sf reflect.StructField) bool {
	tag := strings.Split(sf.Tag.Get("json"), ",")[0]
	return sf.Name == "File" || tag == "file"
}

// ChangedSources は索引を作った後に変わった（または足された）ソースの数と、新しい順の
// 最初の数件。消えたファイルは数えない（GPATH との突き合わせはしない）。
type ChangedSources struct {
	Count  int      `json:"count"`
	Newest []string `json:"newest"`
}

const changedSample = 5

// changedSources はツリーを歩いて、古い方の索引より新しいソースを数える。
func (e *Engine) changedSources() *ChangedSources {
	built := e.indexBuiltTime()
	if built.IsZero() {
		return nil
	}
	n, newest, ok := search.NewerSources(e.Root, built, changedSample)
	if !ok {
		return nil
	}
	return &ChangedSources{Count: n, Newest: newest}
}
