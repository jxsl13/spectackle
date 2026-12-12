package drift

import (
	"os"
	"strings"
	"testing"

	"github.com/jxsl13/spectackle/internal/workspace"
)

func TestLoadDiagReportsMalformedRows(t *testing.T) {
	ws := workspace.Root{Dir: t.TempDir()}
	if err := ws.EnsureScaffold(""); err != nil {
		t.Fatal(err)
	}
	good := "R-001\tgo:p.F\tf.go\t3-5\tabc\tdef\n"
	body := header + good +
		"<<<<<<< HEAD\n" +
		"R-002\tgo:p.G\tf.go\t7-9\tabc\tdef\n" +
		"=======\n" +
		"R-002\tgo:p.G\tf.go\t7-9\tabc\n" + // 5 fields
		">>>>>>> branch\n"
	if err := os.WriteFile(ws.AnchorsPath(), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	anchors, bad, err := LoadDiag(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(anchors) != 2 || anchors[0].Rule != "R-001" || anchors[1].Rule != "R-002" {
		t.Fatalf("valid rows must still load: %+v", anchors)
	}
	want := []Malformed{
		{Line: 3, Text: "<<<<<<< HEAD", Reason: "conflict-marker"},
		{Line: 5, Text: "=======", Reason: "conflict-marker"},
		{Line: 6, Text: "R-002\tgo:p.G\tf.go\t7-9\tabc", Reason: "field-count"},
		{Line: 7, Text: ">>>>>>> branch", Reason: "conflict-marker"},
	}
	if len(bad) != len(want) {
		t.Fatalf("malformed = %+v, want %+v", bad, want)
	}
	for i := range want {
		if bad[i] != want[i] {
			t.Errorf("malformed[%d] = %+v, want %+v", i, bad[i], want[i])
		}
	}
	// Load stays a silent wrapper
	if a, err := Load(ws); err != nil || len(a) != 2 {
		t.Fatalf("Load = %v, %v", a, err)
	}
}

func TestSaveDedupesRuleNodeRows(t *testing.T) {
	ws := workspace.Root{Dir: t.TempDir()}
	a := Anchor{Rule: "R-001", Node: "go:p.F", File: "f.go", Start: 1, End: 2, CHash: "c1", RHash: "r"}
	dup := a
	dup.CHash = "c2"
	other := Anchor{Rule: "R-001", Node: "go:p.G", File: "f.go", Start: 3, End: 4, CHash: "c3", RHash: "r"}
	if err := Save(ws, []Anchor{a, other, dup}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].CHash != "c1" || got[1].Node != "go:p.G" {
		t.Fatalf("dedupe must keep the first row per (rule,node): %+v", got)
	}
	raw, _ := os.ReadFile(ws.AnchorsPath())
	if strings.Count(string(raw), "go:p.F") != 1 {
		t.Fatalf("file still holds duplicates:\n%s", raw)
	}
}
