package search

import "testing"

func TestSplitTernaryTransitions(t *testing.T) {
	in := []StateTransition{
		{From: []string{"ST_B"}, ToExpr: "c ? ST_C : ST_D", Line: 11},
		{From: []string{"ST_A"}, ToExpr: "c ? next(s) : ST_D", Line: 12},
		{From: []string{"ST_A"}, ToExpr: "a ? (b ? ST_C : ST_D) : ST_E", Line: 13},
		{From: []string{"ST_A"}, To: "ST_B", Line: 14},
	}
	out := splitTernaryTransitions(in)
	if len(out) != 5 || out[0].To != "ST_C" || out[1].To != "ST_D" || out[0].Line != 11 {
		t.Fatalf("got %+v", out)
	}
	if out[2].ToExpr == "" || out[3].ToExpr == "" || out[4].To != "ST_B" {
		t.Errorf("non-constant or nested arms must stay as expressions: %+v", out[2:])
	}
}
