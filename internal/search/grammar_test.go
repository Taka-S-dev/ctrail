package search

import (
	"strconv"
	"strings"
	"testing"
)

func spanNames(spans []funcSpan) string {
	var out []string
	for _, s := range spans {
		k := ""
		if s.Grammar {
			k = "@"
		}
		out = append(out, k+s.Name+":"+strconv.Itoa(s.Start)+"-"+strconv.Itoa(s.End))
	}
	return strings.Join(out, " ")
}

// yacc の規則のアクションは、規則の名前の範囲になる。前置きと後ろの C の関数も取れる
func TestGrammarSpansYacc(t *testing.T) {
	src := `%{
static void helper(void)
{
}
%}
%union
{
	int ival;
}
%%
top:	stmt
	|	top stmt { add(); }
	;
stmt
	:	INSERT
		{
			start_row();
			if (x) { y(); }
		}
		LPAREN list RPAREN
		{ insert_tuple(); }
	;
%%
void finish(void)
{
	insert_tuple();
}
`
	got := spanNames(grammarSpans(codeOnlyLines(strings.Split(src, "\n")), false))
	want := "helper:2-4 @top:12-12 @stmt:16-19 @stmt:21-21 finish:24-27"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// lex のアクションは、パターンの名前の範囲になる。<SC>{ のまとまりの括弧は数えない
func TestGrammarSpansLex(t *testing.T) {
	src := `%{
#include "x.h"
%}
digit [0-9]
%%
{digit}+	{
			yylval = atoi(yytext);
			return NUM;
		}
<xc>{
"*/"		{ BEGIN(INITIAL); }
[^*]+		{ /* skip */ }
}
[ \t]+		;
.		return unknown_char(yytext[0]);
%%
int unknown_char(int c)
{
	return c;
}
`
	got := spanNames(grammarSpans(codeOnlyLines(strings.Split(src, "\n")), true))
	want := "@{digit}+:6-9 @(pattern):11-11 @[^*]+:12-12 @[ \\t]+:14-14 @.:15-15 unknown_char:17-20"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
