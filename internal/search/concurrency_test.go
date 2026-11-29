package search

import (
	"path/filepath"
	"sync"
	"testing"
)

// 同時に問い合わせながら索引を作り直しても、控えの読み書きが競合しない。
// `go test -race` で走らせたときに意味を持つ（競合検出器なしでは落ちることはない）。
func TestCachesSurviveConcurrentQueriesAndRebuilds(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "GTAGS"), "x")
	src := filepath.Join(dir, "a.c")
	writeFile(t, src, "int a;\n")
	resetBinCache(t)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				resolveGlobalBin()
				resolveGtagsBin()
				g := IndexGen(dir)
				key := gtagsCacheKey(dir, "w")
				_gtagsDefCache.Store(key, gtagsDefEntry{gen: g})
				if v, ok := _gtagsDefCache.Load(key); ok {
					_ = v.(gtagsDefEntry).gen == IndexGen(dir)
				}
				_ = GtagsDefsPreloaded(dir)
				if _, err := CachedLines(src); err != nil {
					t.Error(err)
					return
				}
				if i == 0 && j%10 == 0 {
					BumpIndexGen(dir)
				}
			}
		}(i)
	}
	wg.Wait()
	_gtagsDefCache.Delete(gtagsCacheKey(dir, "w"))
}

// resetBinCache はバイナリの控えを空にして、同時に初めて引く場面を作る。
func resetBinCache(t *testing.T) {
	t.Helper()
	_binMu.Lock()
	gb, gs, tb := _globalBinCache, _globalBinSource, _gtagsBinCache
	_globalBinCache, _globalBinSource, _gtagsBinCache = "", "", ""
	_binMu.Unlock()
	t.Cleanup(func() {
		_binMu.Lock()
		if _globalBinCache == "" {
			_globalBinCache, _globalBinSource = gb, gs
		}
		if _gtagsBinCache == "" {
			_gtagsBinCache = tb
		}
		_binMu.Unlock()
	})
}
