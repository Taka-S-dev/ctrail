#include "boot.h"

/* 文法のアクションからしか呼ばれない関数 */
void insert_one_tuple(void)
{
}

void start_row(void)
{
}

void report_error(const char *msg)
{
	(void)msg;
}

int main(void)
{
	finish_parse();
	return 0;
}

// want callers insert_one_tuple = Boot_InsertStmt finish_parse
// want callers-kind insert_one_tuple = Boot_InsertStmt:grammar finish_parse:call
// want callers start_row = Boot_InsertStmt
// want callers count_column = boot_column_list
// want unused-global . =
