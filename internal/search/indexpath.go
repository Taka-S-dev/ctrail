package search

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 索引（tags）が名指ししたファイルを開いてよいかの確認。
//
// tags の欄は tagsFilePath で字面の上ではツリーの中に収めてあるが、ツリーの中の
// シンボリックリンクがツリーの外（や \\host\share）を指していれば、開いた先は外になる。
// クローンしたリポジトリはリンクを含められるので、索引が名指ししたファイルを実際に
// 開く所（定義の一覧を返す所と、読み違いの解決で次の行を読む所）でだけ、リンクを
// 辿って外に出ないかを見る。tags の全行を読む所では見ない（Linux の tags は数百万行）。
//
// リンクを辿るのに filepath.EvalSymlinks は使わない。リンクの先が UNC だと、
// 外かどうかを決める前にその先を Lstat してしまい、そこで資格情報が送られる。
// ルートから1段ずつ Lstat し、リンクの先は字面で確かめてから進む。

// indexRootCache はルート → リンクを解いたルート（"" は解けなかった）。
var indexRootCache sync.Map

// maxLinkHops はリンクを辿る回数の上限（循環するリンクで止まらないため）。
const maxLinkHops = 40

func resolvedIndexRoot(root string) string {
	if v, ok := indexRootCache.Load(root); ok {
		return v.(string)
	}
	r := ""
	if abs, err := filepath.Abs(root); err == nil {
		if ev, err := filepath.EvalSymlinks(abs); err == nil && !isUNCOrDevicePath(ev) {
			r = filepath.Clean(ev)
		}
	}
	indexRootCache.Store(root, r)
	return r
}

// dirVerdicts は1回の問い合わせの中だけで使う、フォルダ → リンクを解いたフォルダの控え
// （"" は開いてはいけない）。同じフォルダのファイルが並ぶ一覧で Lstat を繰り返さないため。
// 問い合わせをまたいで持たないのは、後からフォルダがリンクに差し替えられたり、無かった
// フォルダが作られたりしたとき、古い判定のまま開いてしまうから。
type dirVerdicts map[string]string

// indexedFileInTree は、索引が名指しした p（tagsFilePath を通った絶対パス）が、
// リンクを辿ってもルートの中に収まるかを返す。存在しないファイルは開けないので通す。
// 判定は控えずに毎回ルートから辿る（開く直前に呼ぶ）。
func indexedFileInTree(root, p string) bool {
	return indexedFileInTreeMemo(root, p, nil)
}

func indexedFileInTreeMemo(root, p string, memo dirVerdicts) bool {
	if isUNCOrDevicePath(p) {
		return false
	}
	rr := resolvedIndexRoot(root)
	if rr == "" {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	if !pathWithin(absRoot, p) {
		return false
	}
	dir := filepath.Dir(p)
	rd, cached := memo[dir]
	if !cached {
		rd = ""
		missing := false
		if rel, err := filepath.Rel(absRoot, dir); err == nil {
			hops := 0
			if d, m, ok := resolveUnder(rr, absRoot, rr, splitRel(rel), &hops); ok {
				rd, missing = d, m
			}
		}
		// 無いフォルダの判定は控えない（後で作られたら中身を見直す）
		if memo != nil && !missing {
			memo[dir] = rd
		}
	}
	if rd == "" {
		return false
	}
	hops := 0
	_, _, ok := resolveUnder(rr, absRoot, rd, []string{filepath.Base(p)}, &hops)
	return ok
}

func splitRel(rel string) []string {
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == "" {
		return nil
	}
	return strings.Split(rel, "/")
}

// resolveUnder は cur（リンクを解いた、rr の中のフォルダ）から comps を1段ずつ進み、
// リンクを解いたパスを返す。リンクの先が UNC・デバイス・rr の外なら ok=false で、
// その先には触らない。途中が存在しなければ、そこから先は開けないので字面のまま返し、
// missing=true にする。alias は rr のリンクを解く前の字面（同じフォルダ）で、リンクの先が
// その字面で書かれていても rr の中として扱う（macOS の /var は /private/var のリンク）。
func resolveUnder(rr, alias, cur string, comps []string, hops *int) (resolved string, missing, ok bool) {
	for i, c := range comps {
		if c == "" || c == "." {
			continue
		}
		if c == ".." {
			cur = filepath.Dir(cur)
			if !pathWithin(rr, cur) {
				return "", false, false
			}
			continue
		}
		next := filepath.Join(cur, c)
		fi, err := os.Lstat(next)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return filepath.Join(append([]string{next}, comps[i+1:]...)...), true, true
			}
			return "", false, false
		}
		// Windows のジャンクション（mklink /J、権限なしで作れる）は ModeSymlink ではなく
		// ModeIrregular で返る。普通のフォルダとして進むと外へ出られるので、リンクと同じに扱う
		if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
			cur = next
			continue
		}
		*hops++
		if *hops > maxLinkHops {
			return "", false, false
		}
		target, err := os.Readlink(next)
		if err != nil || target == "" || isUNCOrDevicePath(target) {
			return "", false, false
		}
		if !filepath.IsAbs(target) {
			if filepath.VolumeName(target) != "" || strings.HasPrefix(target, `\`) || strings.HasPrefix(target, "/") {
				return "", false, false // ドライブ相対・ルート相対: どこを指すか決めにくいので開かない
			}
			target = filepath.Join(cur, target)
		}
		target = filepath.Clean(target)
		if alias != rr && !pathWithin(rr, target) && pathWithin(alias, target) {
			if rel, err := filepath.Rel(alias, target); err == nil {
				target = filepath.Join(rr, rel)
			}
		}
		if isUNCOrDevicePath(target) || !pathWithin(rr, target) {
			return "", false, false
		}
		// リンクの先もまたリンクを含みうるので、rr から辿り直す
		rel, err := filepath.Rel(rr, target)
		if err != nil {
			return "", false, false
		}
		r, m, ok := resolveUnder(rr, alias, rr, splitRel(rel), hops)
		if !ok {
			return "", false, false
		}
		if m {
			return filepath.Join(append([]string{r}, comps[i+1:]...)...), true, true
		}
		cur = r
	}
	return cur, false, true
}

// dropIndexedHitsOutside は、索引から作った定義の一覧から、リンクを辿るとルートの外に
// 出るファイルのものを落とす。一覧の先で必ず開かれるので、返す前に見る。
func dropIndexedHitsOutside(root string, hits []DefHit) []DefHit {
	if len(hits) == 0 {
		return hits
	}
	out := hits[:0:0]
	memo := dirVerdicts{}
	for _, h := range hits {
		if indexedFileInTreeMemo(root, h.File, memo) {
			out = append(out, h)
		}
	}
	return out
}

// indexedLines は索引が名指ししたファイルの行を、ルートの外に出ないときだけ読む。
func indexedLines(root, p string) ([]string, error) {
	if !indexedFileInTree(root, p) {
		return nil, fs.ErrPermission
	}
	return CachedLines(p)
}

// TreeFilePath は、ツリーの中のファイルを指すはずの相対パス rel（#include の行や索引の
// 欄から来たもの）を、開いてよい絶対パスにする。UNC やデバイスの名前、ツリーの外の
// 絶対パス、../ で抜けるもの、リンクで外に出るものは ok=false（触らない）。
func TreeFilePath(root, rel string) (string, bool) {
	p, ok := tagsFilePath(root, rel)
	if !ok || !indexedFileInTree(root, p) {
		return "", false
	}
	return p, true
}

// TreeRelPath は、ツリーの中のファイルに書かれた相対の道 rel（Kconfig の source の道など）を、
// base（root か、そのファイルのディレクトリ）からの道として root の中に解決する。絶対の道、
// ドライブ名の付いた道、/ か \ で始まる道、UNC やデバイスの道は使わない（ファイルを調べる
// だけでも Windows では別のホストへつなぎに行く）。字面で root の外に出る道も、ツリーの中の
// リンクを辿ると外（や UNC）に出る道も使わない（indexedFileInTree と同じ確かめ方）。
// ok が false の道は、調べも答えにもしないこと。
func TreeRelPath(root, base, rel string) (string, bool) {
	if rel == "" || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" || isUNCOrDevicePath(rel) ||
		rel[0] == '/' || rel[0] == '\\' {
		return "", false
	}
	p := filepath.Clean(filepath.Join(base, filepath.FromSlash(rel)))
	if !pathWithin(root, p) || !indexedFileInTree(root, p) {
		return "", false
	}
	return p, true
}

// TreeFile は root の中の決まった名前のファイル（rel は / 区切り）を、リンクを辿っても root の
// 中に収まるときだけ返す（build/compile_commands.json の build がツリーの外へのリンク、を防ぐ）。
func TreeFile(root, rel string) (string, bool) {
	return TreeRelPath(root, root, rel)
}

// inTreeText は p（絶対の道）が UNC やデバイスの道でなく、字面で root の中にあるか。
// 開かない道（-I のディレクトリを文字として比べるだけ）にだけ使う。開く道は TreeRelPath で。
func inTreeText(root, p string) bool {
	return !isUNCOrDevicePath(p) && pathWithin(root, p)
}
