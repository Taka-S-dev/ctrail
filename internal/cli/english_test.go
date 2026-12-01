package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

// 利用者に見える文字列（エラー、ヒント、進み具合）はすべて英語にする。
// コメントは日本語で書くので、文字列リテラルだけを見る。テストのファイルは
// 日本語の入力（SJIS のソースなど）を扱うので外す。
func TestNoJapaneseInStringLiterals(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if n := info.Name(); n == "testdata" || (strings.HasPrefix(n, ".") && n != "." && n != "..") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, p, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			bl, ok := n.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				return true
			}
			for _, r := range bl.Value {
				if unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han) {
					t.Errorf("%s: user-visible text must be English: %s", fs.Position(bl.Pos()), bl.Value)
					break
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
