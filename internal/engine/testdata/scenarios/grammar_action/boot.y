%{
/* yacc の文法。規則のアクションの中の呼び出し（postgres の bootparse.y） */
#include "boot.h"

static int column_count;

static void count_column(void)
{
	column_count++;
}
%}

%union
{
	int ival;
}

%token INSERT_TUPLE LPAREN RPAREN ID

%%

TopLevel:
		  Boot_Queries
		;

Boot_Queries:
		  Boot_InsertStmt
		| Boot_Queries Boot_InsertStmt
		;

Boot_InsertStmt:
		  INSERT_TUPLE
				{
					start_row();
				}
		  LPAREN boot_column_list RPAREN
				{
					if (column_count != 2)
						report_error("columns: '}'");
					insert_one_tuple();
				}
		;

boot_column_list:
		  ID			{ count_column(); }
		| boot_column_list ID	{ count_column(); }
		;

%%

void finish_parse(void)
{
	insert_one_tuple();
}
