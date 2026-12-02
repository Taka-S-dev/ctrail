package engine

import (
	"context"
	"regexp"
	"sync"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// absentName は name がツリーのどこにも出てこないと、呼び出し元を探さずに言い切れるか。ctags と
// gtags のどちらにも定義が無く、gtags の定義の無い名前の参照（GSYMS）にも無いとき（定義の
// 無い名前の参照は GSYMS にだけ入る）、索引が読まないファイルも含めて呼び出し元の検索が読む
// ファイルに字句として出てこないとき。索引が無いか古いか、引けなかったときは false（探して
// みるまで分からない）。綴りの誤りに、木全体を探してから「無い」と答えると数秒かかる。
func (e *Engine) absentName(ctx context.Context, name string) bool {
	if !reIdent.MatchString(name) || !search.GtagsAvailable(e.Root) || e.IndexStale() {
		return false
	}
	if e.knownName(ctx, name) || len(e.syscallDefs(name)) > 0 {
		return false
	}
	// 2 つの問い合わせは並べて引く（1 つがプロセス 1 つ）
	var defs, refs []search.DefHit
	var defErr error
	refsOK := false
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defs, defErr = search.GtagsFindDefinitions(ctx, name, e.Root)
	}()
	go func() {
		defer wg.Done()
		refs, refsOK = search.GtagsUndefinedRefLines(ctx, name, e.Root)
	}()
	wg.Wait()
	if defErr != nil || len(defs) > 0 || !refsOK || len(refs) > 0 {
		return false
	}
	// 索引が読まないファイル（.inc、索引から外した拡張子）でだけ使われている名前もある。
	// 呼び出し元の検索が読むファイルを、字句として 1 か所あるかだけ見る（木全体の呼び出し元の
	// 検索より軽い。見つかれば探してから答える）
	// コメントと文字列の中だけの出現（説明やテストの印）は数えない。多すぎれば探す
	h, err := search.SearchHits(ctx, search.Options{
		Pattern: name, Dir: e.Root, CaseSensitive: true, WordRegexp: true,
		FileGlob: search.SourceGlob + ",*.S", ContextLines: -1, MaxResults: absentTextHits,
	})
	if err != nil || h.Truncated {
		return false
	}
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
	for _, m := range h.Matches {
		lines, err := search.CachedLines(m.File)
		if err != nil || m.Line < 1 || m.Line > len(lines) {
			return false
		}
		if re.MatchString(search.CodeLines(lines)[m.Line-1]) {
			return false
		}
	}
	return true
}

// absentTextHits は absentName が中身を確かめる字句の出現の数の上限。
const absentTextHits = 50
