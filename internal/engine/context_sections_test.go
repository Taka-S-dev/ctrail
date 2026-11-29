package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sectionOf(ss []ContextSection, name string) ContextSection {
	for _, s := range ss {
		if s.Name == name {
			return s
		}
	}
	return ContextSection{}
}

// 呼び元を引けなかったことを「呼び元なし」に見せず、呼び先を切ったことを全部に見せない
func TestContextSectionsKeepFailureAndTruncation(t *testing.T) {
	callees := CalleesResult{Truncated: true}
	ss := contextSections("f", callees, nil, CallersResult{}, errors.New("rg: broken pipe"))
	if s := sectionOf(ss, "callers"); s.State != SectionFailed || !strings.Contains(s.Reason, "broken pipe") {
		t.Errorf("want callers failed with the reason, got %+v", s)
	}
	if s := sectionOf(ss, "callees"); s.State != SectionPartial || s.Reason == "" {
		t.Errorf("want callees partial with a reason, got %+v", s)
	}
	ss = contextSections("f", CalleesResult{}, nil, CallersResult{Unsure: 2}, nil)
	if s := sectionOf(ss, "callees"); s.State != SectionOK {
		t.Errorf("want callees ok, got %+v", s)
	}
	if s := sectionOf(ss, "callers"); s.State != SectionPartial || !strings.Contains(s.Reason, "2 call(s)") {
		t.Errorf("want callers partial for the uncounted table calls, got %+v", s)
	}
}

// 呼び元を上限で切ったときは、その部分を partial と言う
func TestContextMarksCutCallersPartial(t *testing.T) {
	requireIndexers(t)
	dir := t.TempDir()
	var src strings.Builder
	src.WriteString("int target(int x)\n{\n\treturn x + 1;\n}\n")
	for i := 0; i < contextMaxCallers+3; i++ {
		fmt.Fprintf(&src, "\nint user%02d(void)\n{\n\treturn target(%d);\n}\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range e.Index(context.Background(), IndexOptions{Gtags: true, Ctags: true}, nil).Steps {
		if !s.OK {
			t.Fatalf("index %s: %s", s.Index, s.Message)
		}
	}
	r, err := e.Context(context.Background(), "target", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Callers) != contextMaxCallers {
		t.Fatalf("setup: want %d callers shown, got %d", contextMaxCallers, len(r.Callers))
	}
	if s := sectionOf(r.Sections, "callers"); s.State != SectionPartial {
		t.Errorf("want callers partial, got %+v", r.Sections)
	}
	if s := sectionOf(r.Sections, "callees"); s.State != SectionOK {
		t.Errorf("want callees ok, got %+v", r.Sections)
	}
	if !r.Truncated {
		t.Error("want truncated when a section is partial")
	}
	// 切ったことは callers の section が言う。hint で同じことを繰り返さない
	if r.Hint != "" {
		t.Errorf("hint repeats the section: %q", r.Hint)
	}
}
