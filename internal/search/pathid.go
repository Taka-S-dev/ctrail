package search

import (
	"path/filepath"
	"runtime"
	"strings"
)

// パスの扱いは 3 つに分ける。混ぜると、大文字小文字だけが違う別のファイルを
// 同じものとして数えたり、逆に同じファイルを別のものとして数えたりする。
//
//   - 表示用のパス: 索引や rg が返した綴りのまま。ここでは手を加えない
//   - ファイルの同一性: FileKey / SamePath / PathUnder。表やキャッシュのキーと、
//     2 つのパスが同じファイルかの判定に使う
//   - 利用者の末尾指定: PathHasSuffix。`foo.c` や `lib/foo.c` で候補を絞るとき
//
// 大文字小文字を畳むのは、ファイルシステムが区別しないときだけにする。Linux の
// ext4 などでは A.c と a.c は別のファイルで、畳むと片方の答えがもう片方に混ざる。
// ディレクトリごとに区別の有無を変えられる環境（NTFS の大文字小文字区別の設定、
// macOS の区別する APFS）もあるが、問い合わせのたびに実ファイルで確かめるのは
// 重いので、OS の既定で決める。

// PathsFoldCase はファイルの同一性で大文字小文字を畳むか。Windows と macOS の既定の
// ファイルシステムは区別しない。テストで区別する側の動きを見るために変数にしてある。
var PathsFoldCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// FileKey はファイルの同一性を比べるためのキー。区切りを / にそろえ、. や .. を畳み、
// 大文字小文字を区別しないファイルシステムでだけ小文字にする。ドライブ文字は
// どちらでも大文字にそろえる（AI が組み立てた Windows パスは c: のことがある）。
// 表示には使わない。
func FileKey(p string) string {
	if p == "" {
		return ""
	}
	k := filepath.ToSlash(filepath.Clean(p))
	if PathsFoldCase {
		return strings.ToLower(k)
	}
	if len(k) >= 2 && k[1] == ':' {
		k = strings.ToUpper(k[:1]) + k[1:]
	}
	return k
}

// SamePath は 2 つのパスが同じファイルを指すか（同じ基準からの相対どうし、または
// 絶対パスどうし）。末尾が合うだけでは同じにしない（Linux の lib/x.c と tools/lib/x.c）。
func SamePath(a, b string) bool { return FileKey(a) == FileKey(b) }

// PathUnder は file が dir そのものか、その下にあるか。
func PathUnder(file, dir string) bool {
	f, d := FileKey(file), strings.TrimSuffix(FileKey(dir), "/")
	return f == d || strings.HasPrefix(f, d+"/")
}

// PathHasSuffix は path が、利用者の書いた末尾 suffix（`foo.c`、`lib/foo.c`）で
// 終わるか。区切りの境目でだけ合わせる（`myfoo.c` は `foo.c` に当たらない）。
// 大文字小文字の扱いは FileKey と同じ。
func PathHasSuffix(path, suffix string) bool {
	p, s := FileKey(path), FileKey(suffix)
	if s == "" || s == "." {
		return false
	}
	return p == s || strings.HasSuffix(p, "/"+s)
}
