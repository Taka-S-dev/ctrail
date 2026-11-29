package search

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// 索引の世代。
//
// 索引（GTAGS・GRTAGS・GPATH と tags）から作った控え（定義・参照の結果、全定義の表、
// リンケージ、メンバーの持ち主、include の表など）は、索引が作り直されたら捨てる。
// 自分で作り直したときは分かるが、別のプロセス（もう 1 つの ctrail index や外から
// 実行した global -u）が作り直したときは知らせが来ない。そこで、控えには作ったときの
// 世代を添え、使うときに今の世代と比べる。「無かった」という控えも同じ規則に従う
// （索引の前に引いた空の結果を、作り直した後も返し続けないため）。
//
// 世代は索引のファイルの印（大きさ・更新時刻・ファイルの同一性）が変わるたびに進む。
// 印は速く変化を見つけるためのもので、完全な保証ではない（同じ大きさ・同じ時刻で中身
// だけ変わったものは見えない）。問い合わせのたびに stat すると、呼び出し元の一覧のように
// 1 回の問い合わせで何千回も引く所が重くなるので、印は _indexGenRecheck だけ使い回す。

// indexGenFiles は世代の印に含める索引のファイル。
var indexGenFiles = [...]string{"GTAGS", "GRTAGS", "GPATH", "tags"}

// _indexGenRecheck は印を見直すまでの間。外で作り直した索引にはこれだけ遅れて気づく。
const _indexGenRecheck = time.Second

// fileStamp はファイルの印。無いファイルは零値（ok=false）。
type fileStamp struct {
	ok    bool
	size  int64
	mtime int64
	id    uint64 // ファイルの同一性（置き換えで変わる）。取れない環境では 0
}

func stampOf(fi os.FileInfo) fileStamp {
	return fileStamp{ok: true, size: fi.Size(), mtime: fi.ModTime().UnixNano(), id: fileIdentity(fi)}
}

// FileStamp はファイルの印（大きさ・更新時刻・同一性）を外から比べる形にしたもの。
// 読んだものから作った控えに添え、使う前に今の印と == で比べる。無いファイルは空の印。
type FileStamp struct{ s fileStamp }

// StatFileStamp は path の今の印。
func StatFileStamp(path string) FileStamp { return FileStamp{statStamp(path)} }

func statStamp(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return stampOf(fi)
}

type indexGenState struct {
	dir       string
	mu        sync.Mutex
	stamps    [len(indexGenFiles)]fileStamp
	gen       atomic.Uint64
	checkedAt atomic.Int64 // 印を最後に見た時刻 (UnixNano)。0 は未実施
}

var (
	_indexGens   sync.Map      // indexGenKey(dir) → *indexGenState
	_indexGenSeq atomic.Uint64 // 世代の通し番号。ルートをまたいで重ならない
)

func indexGenKey(dir string) string { return filepath.Clean(dir) }

func indexGenFor(dir string) *indexGenState {
	if v, ok := _indexGens.Load(indexGenKey(dir)); ok {
		return v.(*indexGenState)
	}
	v, _ := _indexGens.LoadOrStore(indexGenKey(dir), &indexGenState{dir: indexGenKey(dir)})
	return v.(*indexGenState)
}

// IndexGen は dir の索引の今の世代を返す。控えを使う前にこれと比べる。
// 0 は返さない（0 は「世代を持たない控え」に使える）。
func IndexGen(dir string) uint64 {
	st := indexGenFor(dir)
	if c := st.checkedAt.Load(); c != 0 && time.Now().UnixNano()-c < int64(_indexGenRecheck) {
		return st.gen.Load()
	}
	return st.refresh(false)
}

// IndexGenNow は印をその場で見直してから世代を返す。裏で作った表を公開する前に、
// 作っている間に索引が変わらなかったかを確かめるのに使う。
func IndexGenNow(dir string) uint64 { return indexGenFor(dir).refresh(false) }

// BumpIndexGen は自分で索引を作り直した（または作り直しに失敗して途中の状態かもしれない）
// ときに呼ぶ。印が同じでも世代を進める（時刻の粒度が粗いと、すぐ後の作り直しで印が
// 変わらないことがある）。
func BumpIndexGen(dir string) uint64 { return indexGenFor(dir).refresh(true) }

func (st *indexGenState) refresh(force bool) uint64 {
	var now [len(indexGenFiles)]fileStamp
	for i, name := range indexGenFiles {
		now[i] = statStamp(filepath.Join(st.dir, name))
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if force || now != st.stamps || st.gen.Load() == 0 {
		st.stamps = now
		st.gen.Store(_indexGenSeq.Add(1))
	}
	st.checkedAt.Store(time.Now().UnixNano())
	return st.gen.Load()
}
