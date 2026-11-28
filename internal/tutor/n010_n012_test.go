package tutor

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/rohanthewiz/bytdb"
)

// N-010: :back on a chapter's first step goes to the previous chapter's
// LAST step, and on the very first step of the curriculum stays put.
func TestBackCrossesAChapterBoundary(t *testing.T) {
	d, buf := newTestDriver(t, 1)
	d.Submit(":back")
	v := d.View()
	if v.Chapter != 0 {
		t.Fatalf("after :back from chapter 2 step 1: chapter %d, want 0", v.Chapter)
	}
	if v.Step != v.Steps {
		t.Errorf("landed on step %d of %d, want the last", v.Step, v.Steps)
	}

	d0, buf0 := newTestDriver(t, 0)
	buf0.Reset()
	d0.Submit(":back")
	if d0.View().Chapter != 0 || !strings.Contains(buf0.String(), "already at the first step") {
		t.Errorf("the curriculum's first step should not move:\n%s", buf0.String())
	}
	if !strings.Contains(buf.String(), "chapter 1:") {
		t.Errorf("the switch was not announced:\n%s", buf.String())
	}
}

// N-011: the skip count is saved with the place and comes back on resume.
func TestSkipsSurviveAResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.db")
	st := openStore(path)
	if _, nop := st.(nopStore); nop {
		t.Fatal("store did not open")
	}
	if err := st.Save(Record{Lesson: "01-x", Step: "s3", Attempts: 1, Skipped: 2}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st = openStore(path)
	defer st.Close()
	r, ok := st.Load("01-x")
	if !ok || r.Skipped != 2 || r.Step != "s3" || r.Attempts != 1 {
		t.Errorf("round trip: %+v %v", r, ok)
	}
}

// A database an older build wrote has no skipped column; opening it adds
// one, and its rows read back with Skipped 0.
func TestProgressStoreMigratesTheSkippedColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	e, err := bytdb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.CreateTable(progressTable, []bytdb.Column{
		{Name: "lesson", Type: bytdb.TString},
		{Name: "step", Type: bytdb.TString},
		{Name: "attempts", Type: bytdb.TInt},
		{Name: "revealed", Type: bytdb.TInt},
		{Name: "updated", Type: bytdb.TInt},
	}, "lesson"); err != nil {
		t.Fatal(err)
	}
	if err := e.Insert(progressTable, "01-x", "s2", int64(3), int64(1), int64(100)); err != nil {
		t.Fatal(err)
	}
	e.Close()

	st := openStore(path)
	defer st.Close()
	if _, nop := st.(nopStore); nop {
		t.Fatal("an old database must migrate, not fall back to no persistence")
	}
	r, ok := st.Load("01-x")
	if !ok || r.Step != "s2" || r.Attempts != 3 || r.Skipped != 0 {
		t.Errorf("old row: %+v %v", r, ok)
	}
	if err := st.Save(Record{Lesson: "02-y", Step: "a", Skipped: 4}); err != nil {
		t.Fatalf("insert into a migrated table: %v", err)
	}
	if r, _ := st.Load("02-y"); r.Skipped != 4 {
		t.Errorf("new row in migrated table: %+v", r)
	}
}

// N-012: prose fits the panel.
func TestWrapProse(t *testing.T) {
	long := "Welcome. You are at a real grsh prompt, in a throwaway playground"
	for _, c := range []struct {
		name string
		in   []string
		max  int
		want []string
	}{
		{"a paragraph that fits keeps its breaks", []string{"short line", "another"}, 40, []string{"short line", "another"}},
		{"one long line reflows its paragraph", []string{long, "seeded with files."}, 40,
			[]string{"Welcome. You are at a real grsh prompt,", "in a throwaway playground seeded with", "files."}},
		{"a code span is never split", []string{"run `ls -l | wc -l` to count them all please"}, 20,
			[]string{"run `ls -l | wc -l`", "to count them all", "please"}},
		{"a span longer than the line overflows rather than splitting", []string{"x `a b c d e f g h` y"}, 6,
			[]string{"x", "`a b c d e f g h`", "y"}},
		{"blank lines separate paragraphs", []string{"aaaa bbbb", "", "cccc"}, 5, []string{"aaaa", "bbbb", "", "cccc"}},
		{"an indented line is a picture", []string{"    a long indented example line"}, 10, []string{"    a long indented example line"}},
		{"list items stay items", []string{"- first item here", "- second"}, 10, []string{"- first", "item here", "- second"}},
	} {
		got := wrapProse(c.in, c.max)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
