// Package model holds the plain data types the search engine returns.
package model

// IfdefFrame は #ifdef/#ifndef/#if などの1段分の条件コンパイルブロックを表す。
type IfdefFrame struct {
	Line      int    `json:"line"`
	Directive string `json:"directive"`
	Condition string `json:"condition"`
	Active    bool   `json:"active"`
	// Taken は #else の枝に入る条件（前の枝の条件をすべて否定したもの。#ifndef X の
	// #else なら X、#if A ... #elif B の #else なら !A && !B）。#else 以外では空
	Taken string `json:"taken,omitempty"`
}

// Match は ripgrep の1件のマッチ結果。
type Match struct {
	ID         string        `json:"id,omitempty"`
	File       string        `json:"file"`
	Line       int           `json:"line"`
	Col        int           `json:"col"`
	Text       string        `json:"text"`
	Kind       string        `json:"kind,omitempty"` // "func" / "define" / "struct" / "enum" / "typedef" / ""
	Snippet    []SnippetLine `json:"snippet,omitempty"`
	IfdefStack []IfdefFrame  `json:"ifdef_stack,omitempty"`
	Query      string        `json:"query,omitempty"`
	NonUTF8    bool          `json:"non_utf8,omitempty"` // ripgrep が UTF-8 として復号できず SJIS/EUC-JP フォールバックを使用
	// Encoding は、日本語などを探したとき UTF-8 ではなく読んだ符号化（"sjis"、"euc-jp"）
	Encoding string `json:"encoding,omitempty"`
	// マッチ行を含む関数（C 系ファイルのみ・特定できた場合のみ）。
	// ヒットを関数単位でまとめてから本体を読めるようにする。
	EnclosingFunc *EnclosingFunc `json:"enclosing_function,omitempty"`
}

// EnclosingFunc は検索ヒットを含む関数の名前と開始行。
type EnclosingFunc struct {
	Name      string `json:"name"`
	StartLine int    `json:"start_line"`
}

// SnippetLine はスニペットの1行。
type SnippetLine struct {
	Line    int    `json:"line"`
	Text    string `json:"text"`
	IsMatch bool   `json:"is_match"`
}
