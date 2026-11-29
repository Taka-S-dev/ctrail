package search

import "testing"

func TestExtractStackDirectiveForms(t *testing.T) {
	lines := []string{
		"#ifdef CONFIG_A /* for foo */", // 1
		"int a;",                        // 2
		"#else /* !CONFIG_A */",         // 3
		"int b;",                        // 4
		"#endif",                        // 5
		"#if(X)",                        // 6
		"int c;",                        // 7
		"#endif // X",                   // 8
		"int d;",                        // 9
	}
	st := extractStack(lines, 2)
	if len(st) != 1 || st[0].Condition != "CONFIG_A" {
		t.Errorf("line 2: %+v", st)
	}
	st = extractStack(lines, 4)
	if len(st) != 1 || st[0].Directive != "else" || st[0].Active {
		t.Errorf("#else with a comment not read as #else: %+v", st)
	}
	st = extractStack(lines, 7)
	if len(st) != 1 || st[0].Condition != "(X)" {
		t.Errorf("#if(X): %+v", st)
	}
	if st = extractStack(lines, 9); len(st) != 0 {
		t.Errorf("stack not closed: %+v", st)
	}
}
