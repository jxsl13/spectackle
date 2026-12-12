package mcpserver

// Rule-write hygiene: applies=[] clears anchors, retire reconciles orphan
// anchors, add canonicalizes and validates the stem.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jxsl13/spectackle/internal/drift"
	"github.com/jxsl13/spectackle/internal/workspace"
)

func anchorCount(t *testing.T, root, rule string) int {
	t.Helper()
	anchors, err := drift.Load(workspace.Root{Dir: root})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range anchors {
		if a.Rule == rule {
			n++
		}
	}
	return n
}

func TestRuleEditEmptyAppliesClearsAnchors(t *testing.T) {
	root := t.TempDir()
	sess := connectRoot(t, root)
	callText(t, sess, "rule", map[string]any{
		"op": "add", "dir": "", "pattern": "U", "stem": "CLR-APP",
		"system": "the widget", "response": "return one",
		"applies": []string{"go:demo.A", "go:demo.B"},
	})
	if n := anchorCount(t, root, "CLR-APP-001"); n != 2 {
		t.Fatalf("setup: want 2 anchors, got %d", n)
	}
	// omitted applies keeps anchors
	callText(t, sess, "rule", map[string]any{"op": "edit", "id": "CLR-APP-001", "rationale": "because"})
	if n := anchorCount(t, root, "CLR-APP-001"); n != 2 {
		t.Fatalf("omitted applies must keep anchors, got %d", n)
	}
	callText(t, sess, "rule", map[string]any{"op": "edit", "id": "CLR-APP-001", "applies": []string{}})
	if n := anchorCount(t, root, "CLR-APP-001"); n != 0 {
		t.Fatalf("applies=[] must remove every anchor row, got %d", n)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".spectackle", "spec.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "{applies:") {
		t.Fatalf("heading must lose its applies suffix:\n%s", raw)
	}
}

func TestRuleRetireReconcilesOrphanAnchors(t *testing.T) {
	root := t.TempDir()
	sess := connectRoot(t, root)
	callText(t, sess, "rule", map[string]any{
		"op": "add", "dir": "", "pattern": "U", "stem": "ORP-ANC",
		"system": "the widget", "response": "return one",
		"applies": []string{"go:demo.A"},
	})
	callText(t, sess, "rule", map[string]any{"op": "retire", "id": "ORP-ANC-001"})
	// leave an orphan row behind, as a stale replay would
	ws := workspace.Root{Dir: root}
	anchors, _ := drift.Load(ws)
	anchors = drift.Upsert(anchors, drift.Anchor{Rule: "ORP-ANC-001", Node: "go:demo.A", File: "-", CHash: "-", RHash: "x"})
	if err := drift.Save(ws, anchors); err != nil {
		t.Fatal(err)
	}
	out := callText(t, sess, "rule", map[string]any{"op": "retire", "id": "ORP-ANC-001"})
	if !strings.Contains(out, "ok removed 1 orphan anchor(s) for retired rule ORP-ANC-001") {
		t.Fatalf("unexpected answer: %q", out)
	}
	if n := anchorCount(t, root, "ORP-ANC-001"); n != 0 {
		t.Fatalf("orphan row must be gone, got %d", n)
	}
	out, isErr := callRaw(t, sess, "rule", map[string]any{"op": "retire", "id": "ORP-ANC-001"})
	if !isErr || !strings.Contains(out, "unknown rule") {
		t.Fatalf("unknown rule without rows must still refuse: %q (err=%v)", out, isErr)
	}
}

func TestRuleAddCanonicalizesAndValidatesStem(t *testing.T) {
	root := t.TempDir()
	sess := connectRoot(t, root)
	out := callText(t, sess, "rule", map[string]any{
		"op": "add", "dir": "", "pattern": "U", "stem": "recorder-profile",
		"system": "the widget", "response": "return one",
	})
	if !strings.Contains(out, "ok RECORDER-PROFILE-001") || !strings.Contains(out, "stem recorder-profile canonicalized to RECORDER-PROFILE") {
		t.Fatalf("lowercase stem must canonicalize: %q", out)
	}
	if chk := callText(t, sess, "check", map[string]any{}); strings.Contains(chk, "E005") {
		t.Fatalf("check must not reject the canonical ID: %q", chk)
	}
	before, _ := os.ReadFile(filepath.Join(root, ".spectackle", "spec.md"))
	out, isErr := callRaw(t, sess, "rule", map[string]any{
		"op": "add", "dir": "", "pattern": "U", "stem": "a_b",
		"system": "the widget", "response": "return two",
	})
	if !isErr || !strings.Contains(out, "yields invalid rule ID") {
		t.Fatalf("invalid stem must refuse: %q (err=%v)", out, isErr)
	}
	after, _ := os.ReadFile(filepath.Join(root, ".spectackle", "spec.md"))
	if string(before) != string(after) {
		t.Fatalf("refused add must not write spec")
	}
}
