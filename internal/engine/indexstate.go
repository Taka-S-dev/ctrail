package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Taka-S-dev/ctrail/internal/search"
)

// IndexStateFile は、索引づくりの進み具合を書くファイル（ルートの作業フォルダの中）。
// ほかのプロセス（status --watch、進み具合の窓、エディタの拡張など）はこれを読むだけで
// 様子が分かる。形は IndexState。
const IndexStateFile = "indexing.json"

// IndexState は索引づくりの進み具合のファイルの中身。作っている間は少なくとも
// indexHeartbeat ごとに Updated を進めるので、Updated が古いまま Done でなければ、作っていた
// プロセスは途中で止まっている。
type IndexState struct {
	PID      int                  `json:"pid"`
	Started  time.Time            `json:"started"`
	Updated  time.Time            `json:"updated"`
	Done     bool                 `json:"done"`
	Progress []IndexStateProgress `json:"progress"`
	Result   *IndexResult         `json:"result,omitempty"`
}

// IndexStateProgress は 1 つの索引の進み具合（経過時間をミリ秒で持つ）。
type IndexStateProgress struct {
	IndexProgress
	ElapsedMS int64 `json:"elapsed_ms"`
}

// StaleAfter は、Updated がこれより古く Done でない状態を「止まった」と見なす間隔。
const indexStateStaleAfter = 10 * time.Second

// Stopped は、作っていたプロセスが終わりを書かずに止まったと見えるか。
func (s IndexState) Stopped(now time.Time) bool {
	return !s.Done && now.Sub(s.Updated) > indexStateStaleAfter
}

// Progresses は進み具合を IndexProgress の並びにする（Elapsed を戻す）。
func (s IndexState) Progresses() []IndexProgress {
	ps := make([]IndexProgress, 0, len(s.Progress))
	for _, p := range s.Progress {
		q := p.IndexProgress
		q.Elapsed = time.Duration(p.ElapsedMS) * time.Millisecond
		ps = append(ps, q)
	}
	return ps
}

// ReadIndexState は root の進み具合のファイルを読む。無ければ ok=false。
func ReadIndexState(root string) (IndexState, bool) {
	var s IndexState
	data, err := os.ReadFile(filepath.Join(search.StateDir(root), IndexStateFile))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return IndexState{}, false
	}
	return s, true
}

// indexStateWriter は 1 回の索引づくりの進み具合をファイルに書く。書けなくても索引づくりは
// 続ける（見せるためだけのもの）。
type indexStateWriter struct {
	mu     sync.Mutex
	root   string
	state  IndexState
	order  []string
	latest map[string]IndexProgress
	last   time.Time
}

func newIndexStateWriter(root string) *indexStateWriter {
	now := time.Now()
	w := &indexStateWriter{root: root, latest: map[string]IndexProgress{},
		state: IndexState{PID: os.Getpid(), Started: now, Updated: now}}
	w.write(true)
	return w
}

// update は 1 つの知らせを受け、少なくとも 1 秒おき（と最後の知らせのとき）に書く。
func (w *indexStateWriter) update(p IndexProgress) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.latest[p.Index]; !ok {
		w.order = append(w.order, p.Index)
	}
	w.latest[p.Index] = p
	w.write(p.Final)
}

// finish は結果を書いて終わりの印を付ける。
func (w *indexStateWriter) finish(r IndexResult) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.state.Done, w.state.Result = true, &r
	w.write(true)
}

func (w *indexStateWriter) write(force bool) {
	now := time.Now()
	if !force && now.Sub(w.last) < time.Second {
		return
	}
	w.last = now
	w.state.Updated = now
	w.state.Progress = w.state.Progress[:0]
	for _, k := range w.order {
		p := w.latest[k]
		w.state.Progress = append(w.state.Progress, IndexStateProgress{IndexProgress: p, ElapsedMS: p.Elapsed.Milliseconds()})
	}
	data, err := json.Marshal(w.state)
	if err != nil || search.EnsureStateDir(w.root) != nil {
		return
	}
	dir := search.StateDir(w.root)
	// 作業フォルダがリンク（やジャンクション）なら書かない。ツリーに仕込まれたリンクを辿って、
	// ツリーの外のファイルを書き換えないため
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return
	}
	// 読む側が書きかけを読まないよう、別の名前に書いてから置き換える。一時ファイルは毎回
	// 新しく作る（決まった名前だと、その名前に仕込まれたリンクを辿って書いてしまう）
	f, err := os.CreateTemp(dir, IndexStateFile+".*.tmp")
	if err != nil {
		return
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	if cerr := f.Close(); werr != nil || cerr != nil {
		os.Remove(tmp)
		return
	}
	for i := 0; i < 5; i++ {
		// 置き換えは、置き換え先がリンクでもリンクそのものを置き換える（辿らない）
		if os.Rename(tmp, filepath.Join(dir, IndexStateFile)) == nil {
			return
		}
		time.Sleep(20 * time.Millisecond) // Windows: 読む側が開いている間は置き換えられない
	}
	os.Remove(tmp)
}
