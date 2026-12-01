package search

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// StateDirName は対象ツリーのルートに作る作業フォルダの名前。
// 派生キャッシュ（マクロ名の表・参照マップ）と設定をここに置く。
// 中に `*` だけの .gitignore を置くので、git には載らない。
const StateDirName = ".ctrail"

// StateDir は root の作業フォルダのパスを返す（作りはしない）。
func StateDir(root string) string { return filepath.Join(root, StateDirName) }

// stateFile は作業フォルダの中のファイルのパスを返す（作りはしない）。
func stateFile(root, name string) string { return filepath.Join(StateDir(root), name) }

// EnsureStateDir は作業フォルダを作り、git に無視させる .gitignore を置く。
// 書き込む直前にだけ呼ぶ。読むだけの問い合わせでツリーに何かを作らないため。
// 作業フォルダがリンク（やジャンクション）なら、エラーを返して何も書かせない。ツリーに
// 仕込まれたリンクを辿って、ツリーの外のファイルを作ったり書き換えたりしないため。
func EnsureStateDir(root string) error {
	dir := StateDir(root)
	if fi, err := os.Lstat(dir); err == nil && (fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !fi.IsDir()) {
		return fmt.Errorf("%s is a link or not a folder; ctrail writes nothing there", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ign := filepath.Join(dir, ".gitignore")
	if _, err := os.Stat(ign); os.IsNotExist(err) {
		_ = os.WriteFile(ign, []byte("*\n"), 0o644)
	}
	return nil
}

// userStateDir はツリーに依らない状態（gtags の起動経路の判定など）の置き場所。
// 実行ファイルの隣は go install 先で、書けるとは限らないので使わない。
func userStateDir() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return os.TempDir()
	}
	dir := filepath.Join(base, "ctrail")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// _staleFreshFor は「古くない」という判定を使い回す長さ。判定はツリーの走査で、
// 手元で試したときは linux（約 9 万ファイル）で 0.3〜1.6 秒ほどかかった。呼ぶたびに
// 起動し直す CLI で毎回払うと、問い合わせそのものより重くなる。編集してから 1 分は気づかない
// ことがあるが、行のずれは別に直す（HealLine）ので、ここで見落とすのは
// 「索引の後に足したもの」だけになる。
const _staleFreshFor = 60 * time.Second

// staleMemo は鮮度の判定の控え。索引（GTAGS か tags）の更新時刻ごとに持つ。
// 「古い」は索引を作り直すまで変わらないので期限なしで使い、
// 「古くない」は _staleFreshFor だけ使う。
type staleMemo struct {
	Root       string `json:"root"`
	GtagsMtime int64  `json:"gtags_mtime"` // 判定した索引の更新時刻（tags の控えでも同じ名前）
	CheckedAt  int64  `json:"checked_at"`
	Stale      bool   `json:"stale"`
}

var _staleMemos sync.Map // staleMemoKey(dir, index) → staleMemo

// staleMemoKey は控えのキー。GTAGS は前からのキー（ルートだけ）のままにして、
// 前の版が残した控えを読めるようにする。
func staleMemoKey(dir, index string) string {
	if index == "GTAGS" {
		return staleKey(dir)
	}
	return staleKey(dir) + "|" + index
}

// staleMemoPath は控えを置く場所。読むだけの問い合わせでツリーに何かを作らない
// ため、対象のツリーではなく利用者のキャッシュフォルダに置く。
func staleMemoPath(key string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return filepath.Join(userStateDir(), fmt.Sprintf("stale-%016x.json", h.Sum64()))
}

func loadStaleMemo(dir, index string) (staleMemo, bool) {
	key := staleMemoKey(dir, index)
	if v, ok := _staleMemos.Load(key); ok {
		return v.(staleMemo), true
	}
	b, err := os.ReadFile(staleMemoPath(key))
	if err != nil {
		return staleMemo{}, false
	}
	var m staleMemo
	if json.Unmarshal(b, &m) != nil || m.Root != key {
		return staleMemo{}, false
	}
	return m, true
}

func storeStaleMemo(dir, index string, m staleMemo) {
	key := staleMemoKey(dir, index)
	m.Root = key
	_staleMemos.Store(key, m)
	if b, err := json.Marshal(m); err == nil {
		_ = os.WriteFile(staleMemoPath(key), b, 0o644)
	}
}

// GtagsStale は索引より新しいソースがあるかを返す。前の判定が使える間は
// 走査しない（_staleFreshFor）。第 2 戻り値は索引があったか。
func GtagsStale(dir string) (stale, indexed bool) {
	f, _ := indexFreshness(dir, false, [2]bool{true, false})
	return f == FreshnessStale, f != FreshnessNone
}

// Freshness は索引の鮮度。確かめられなかったこと（unknown）を「新しい」と同じに
// 扱わない。
type Freshness string

const (
	FreshnessNone    Freshness = ""        // 索引が無い
	FreshnessFresh   Freshness = "fresh"   // 索引より新しいソースは無い
	FreshnessStale   Freshness = "stale"   // 索引より新しいソースがある
	FreshnessUnknown Freshness = "unknown" // ツリーを読めず確かめられなかった
)

// freshIndexes は鮮度を見る索引のファイル（gtags、ctags の順）。
var freshIndexes = [2]string{"GTAGS", "tags"}

// IndexFreshness は gtags と ctags の索引それぞれが、ソースより古いかを返す。
// 前の判定が使える間は走査しない（_staleFreshFor）。両方を確かめるときも走査は 1 回。
func IndexFreshness(dir string) (gtags, ctags Freshness) {
	return indexFreshness(dir, false, [2]bool{true, true})
}

// IndexFreshnessNow は IndexFreshness を、前の判定を使わずにその場で確かめる。
func IndexFreshnessNow(dir string) (gtags, ctags Freshness) {
	return indexFreshness(dir, true, [2]bool{true, true})
}

func indexFreshness(dir string, force bool, want [2]bool) (Freshness, Freshness) {
	// 控えに書く索引の時刻は、走査の前に読む（走査の途中で索引が作り直されたら、控えは
	// 古い時刻のものになり、次に使われない）
	var built [2]time.Time
	var present [2]bool
	if want[0] {
		built[0], present[0] = GtagsIndexTime(dir)
	}
	if want[1] {
		if fi, err := os.Stat(filepath.Join(dir, freshIndexes[1])); err == nil {
			built[1], present[1] = fi.ModTime(), true
		}
	}
	var out [2]Freshness
	var need []int
	for i := range out {
		if !present[i] {
			continue
		}
		if !force {
			if m, ok := loadStaleMemo(dir, freshIndexes[i]); ok && m.GtagsMtime == built[i].UnixNano() &&
				(m.Stale || time.Since(time.Unix(0, m.CheckedAt)) < _staleFreshFor) {
				out[i] = freshnessOf(m.Stale)
				continue
			}
		}
		need = append(need, i)
	}
	if len(need) > 0 {
		times := make([]time.Time, len(need))
		for j, i := range need {
			times[j] = built[i]
		}
		newer, readable := sourcesNewerThan(dir, times)
		now := time.Now().UnixNano()
		for j, i := range need {
			if !readable {
				out[i] = FreshnessUnknown
				continue
			}
			out[i] = freshnessOf(newer[j])
			storeStaleMemo(dir, freshIndexes[i], staleMemo{GtagsMtime: built[i].UnixNano(), CheckedAt: now, Stale: newer[j]})
		}
	}
	return out[0], out[1]
}

func freshnessOf(stale bool) Freshness {
	if stale {
		return FreshnessStale
	}
	return FreshnessFresh
}
