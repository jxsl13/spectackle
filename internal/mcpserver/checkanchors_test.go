package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jxsl13/spectackle/internal/drift"
	"github.com/jxsl13/spectackle/internal/workspace"
)

// A function that grows above and inside heals with the CURRENT span, not
// the stamped one.
func TestCheckEvolvedHealRefreshesSpan(t *testing.T) {
	root := t.TempDir()
	src := "package demo\n\nfunc F() int {\n\treturn 1\n}\n"
	if err := os.WriteFile(filepath.Join(root, "demo.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	sess := connectRoot(t, root)
	out := callText(t, sess, "rule", map[string]any{
		"op": "add", "dir": "", "pattern": "U", "stem": "SPN-TST",
		"system": "the span test workspace", "response": "always return the constant 1 from every guarded function",
		"applies": []string{"go:demo.F"},
	})
	if !strings.Contains(out, "ok SPN-TST-001") {
		t.Fatalf("rule add: %q", out)
	}
	// two lines above, one line inside: span 3-5 becomes 6-10
	src2 := "package demo\n\n// a\n// b\n\nfunc F() int {\n\tx := 2\n\t_ = x\n\treturn 2\n}\n"
	if err := os.WriteFile(filepath.Join(root, "demo.go"), []byte(src2), 0o644); err != nil {
		t.Fatal(err)
	}
	out = callText(t, sess, "check", map[string]any{})
	if !strings.Contains(out, "d healed SPN-TST-001 go:demo.F demo.go:6-10 ") {
		t.Fatalf("healed line must carry the new span: %q", out)
	}
	anchors, err := drift.Load(workspace.Root{Dir: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range anchors {
		if a.Rule == "SPN-TST-001" && (a.Start != 6 || a.End != 10 || a.File != "demo.go") {
			t.Fatalf("anchor span not refreshed: %+v", a)
		}
	}
	out = callText(t, sess, "check", map[string]any{})
	if strings.Contains(out, "d healed") || !strings.Contains(out, "#summary errors=0 warnings=0") {
		t.Fatalf("second check must be quiet: %q", out)
	}
}

func TestCheckStaleRowRemovedUnderFix(t *testing.T) {
	root := t.TempDir()
	ws := workspace.Root{Dir: root}
	sess := connectRoot(t, root)
	ghost := drift.Anchor{Rule: "GHOST-TST-001", Node: "go:demo.F", File: "demo.go", Start: 1, End: 2, CHash: "aa", RHash: "bb"}
	if err := drift.Save(ws, []drift.Anchor{ghost}); err != nil {
		t.Fatal(err)
	}
	out := callText(t, sess, "check", map[string]any{})
	if !strings.Contains(out, "d stale GHOST-TST-001") || !strings.Contains(out, "check fix:true") {
		t.Fatalf("stale row must report with a remedy hint: %q", out)
	}
	if a, _ := drift.Load(ws); len(a) != 1 {
		t.Fatalf("row must be kept without fix: %+v", a)
	}
	out = callText(t, sess, "check", map[string]any{"fix": true})
	if !strings.Contains(out, "d stale GHOST-TST-001") || !strings.Contains(out, "removed") {
		t.Fatalf("stale row must render removed under fix: %q", out)
	}
	if a, _ := drift.Load(ws); len(a) != 0 {
		t.Fatalf("row must be removed under fix: %+v", a)
	}
}

func TestCheckMalformedAnchorsReportedNotRewritten(t *testing.T) {
	root := t.TempDir()
	ws := workspace.Root{Dir: root}
	sess := connectRoot(t, root)
	if err := ws.EnsureScaffold(""); err != nil {
		t.Fatal(err)
	}
	body := "# rule\tnode\tfile\tspan\tchash\trhash\n" +
		"GHOST-TST-001\tgo:demo.F\tdemo.go\t1-2\taa\tbb\n" +
		"<<<<<<< HEAD\n"
	if err := os.WriteFile(ws.AnchorsPath(), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	out := callText(t, sess, "check", map[string]any{"fix": true})
	if !strings.Contains(out, "! ANCHOR E .spectackle/anchors.tsv:3 conflict-marker") {
		t.Fatalf("missing malformed finding: %q", out)
	}
	if !strings.Contains(out, "#summary errors=1") {
		t.Fatalf("summary must count the malformed finding: %q", out)
	}
	raw, err := os.ReadFile(ws.AnchorsPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != body {
		t.Fatalf("anchors.tsv must stay byte-identical, got %q", raw)
	}
}

func TestCheckSummaryFirstPageOnly(t *testing.T) {
	root := t.TempDir()
	sess := connectRoot(t, root)
	out := callText(t, sess, "check", map[string]any{})
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "ok check 0 findings (E=0 W=0)") || lines[1] != "#summary errors=0 warnings=0" {
		t.Fatalf("summary must follow the ok line: %q", out)
	}
}
