package mcpserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jxsl13/spectackle/internal/item"
	"github.com/jxsl13/spectackle/internal/journal"
	"github.com/jxsl13/spectackle/internal/workspace"
	"github.com/jxsl13/spectackle/internal/wt"
)

// requireValidateRoot arms feedback.validate=require — the hard archive gate
// this task builds (T-01KYD94M3EFXCBVRVWZCS5KBE9).
func requireValidateRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".spectackle"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".spectackle", "config.yaml"),
		[]byte("schema: v1\nfeedback:\n  validate: require\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := wt.InitTestRepo(root); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	return root
}

// RED-RUN (written before the implementation, per the brief): under
// feedback.validate=require, a done task must NOT reach archived without a
// passing validation verdict — done rolling into archived on the
// orchestrator's say-so is the judge-free gap this task closes.
func TestArchiveRequiresPassingValidation(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "implementer-a")
	sess := connectRoot(t, root)
	task := draftID(t, sess, map[string]any{
		"kind": "task", "title": "implemented but never validated"})
	callText(t, sess, "move", map[string]any{"id": task, "to": "done"})
	out := callText(t, sess, "move", map[string]any{"id": task, "to": "archived"})
	if !strings.Contains(out, "! VALIDATE E") {
		t.Fatalf("archive proceeded without a validation verdict: %q", out)
	}
}

// gitCommitAs commits the working tree through the SAME subject composer the
// server's code-checkpoint writers use. It deliberately does not spell the
// format out: this fixture used to compose "spectackle <FULL ID>: <msg>"
// itself, which the server stopped writing when its git surfaces moved to the
// short display form, so this test kept passing against a subject production no
// longer produced and the diff-binding contract it pins was dead in the field
// (B-01KYS6Y5NKF42). Passing the full ID is still the interesting case — the
// short form is a strict prefix, so attribution must recover both.
func gitCommitAs(t *testing.T, root, fullID, msg string) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", codeCommitSubject(fullID, msg)}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func fullIDOf(t *testing.T, root, prefix string) string {
	t.Helper()
	s, _ := connectRootWithServer(t, root)
	it, ok, err := itemGetForTest(s, prefix)
	if err != nil || !ok {
		t.Fatalf("full ID lookup %q: %v %v", prefix, ok, err)
	}
	return it.ID
}

// The full validation lifecycle: implementer refused, independent validator
// passes, archive derives its note from the verdict.
func TestValidateVerdictLifecycle(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "impl-a")
	impl := connectRoot(t, root)
	task := draftID(t, impl, map[string]any{
		"kind": "task", "title": "adds the feature",
		"targets": []string{"feature.go", "feature_test.go", "docs/feature.md"}})
	full := fullIDOf(t, root, task)
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "feature.md"),
		[]byte("Feature returns the answer.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc Feature() int { return 42 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "feature_test.go"),
		[]byte("package main\n\nimport \"testing\"\n\nfunc TestFeature(t *testing.T) {\n\tif Feature() != 42 {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "implement")
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})

	callText(t, impl, "validate", map[string]any{"id": task})
	out := callText(t, impl, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	if !strings.Contains(out, "validator implemented this") {
		t.Fatalf("implementer verdict not refused: %q", out)
	}
	t.Setenv("SPECTACKLE_AGENT", "val-b")
	val := connectRoot(t, root)
	out = callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	if !strings.Contains(out, "ok validate") || !strings.Contains(out, "pass by val-b") {
		t.Fatalf("independent verdict refused: %q", out)
	}
	out = callText(t, impl, "move", map[string]any{"id": task, "to": "archived"})
	if !strings.Contains(out, "archived") {
		t.Fatalf("archive refused after passing validation: %q", out)
	}
}

// A failing verdict reopens done→active with the findings as the next
// brief, rendered FIRST by get; a clean re-round archives.
func TestValidateFailReopensWithFindingsAsBrief(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "impl-a")
	impl := connectRoot(t, root)
	task := draftID(t, impl, map[string]any{
		"kind": "task", "title": "incomplete first round",
		"targets": []string{"feature.go", "feature_test.go", "docs/feature.md"}})
	full := fullIDOf(t, root, task)
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "feature.md"),
		[]byte("Feature returns the answer.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc Feature() int { return 42 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "feature_test.go"),
		[]byte("package main\n\nimport \"testing\"\n\nfunc TestFeature(t *testing.T) {\n\tif Feature() != 42 {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "round one")
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})

	t.Setenv("SPECTACKLE_AGENT", "val-b")
	val := connectRoot(t, root)
	callText(t, val, "validate", map[string]any{"id": task})
	findings := "the negative-input edge case is unhandled and untested; round two must add the guard and a regression test for it"
	out := callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": false, "findings": findings})
	if !strings.Contains(out, "reopened done→active") {
		t.Fatalf("failing verdict did not reopen: %q", out)
	}
	out = callText(t, impl, "get", map[string]any{"id": task})
	if !strings.Contains(out, " active ") && !strings.Contains(out, "task active") {
		t.Fatalf("item not active after reopen: %q", out)
	}
	if !strings.Contains(out, "validate fail val-b :: "+findings[:40]) {
		t.Fatalf("findings not rendered as the brief: %q", out)
	}
	// round two: touch the code, done, re-validate clean, archive
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc Feature() int { return 42 }\n\nfunc guard() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "round two")
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})
	callText(t, val, "validate", map[string]any{"id": task})
	out = callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	if !strings.Contains(out, "pass by val-b") {
		t.Fatalf("round-two verdict refused: %q", out)
	}
	out = callText(t, impl, "move", map[string]any{"id": task, "to": "archived"})
	if !strings.Contains(out, "archived") {
		t.Fatalf("archive refused after clean round two: %q", out)
	}
}

// Computed findings are not waivable: an untouched declared target blocks a
// bare pass.
func TestValidateWaiverRefusal(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "impl-a")
	impl := connectRoot(t, root)
	task := draftID(t, impl, map[string]any{
		"kind": "task", "title": "declares more than it lands",
		"targets": []string{"feature.go", "ghost.go"}})
	full := fullIDOf(t, root, task)
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "only half")
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})
	t.Setenv("SPECTACKLE_AGENT", "val-b")
	val := connectRoot(t, root)
	out := callText(t, val, "validate", map[string]any{"id": task})
	if !strings.Contains(out, "v untouched ghost.go") {
		t.Fatalf("untouched target not computed: %q", out)
	}
	out = callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	if !strings.Contains(out, "unaddressed findings") || !strings.Contains(out, "untouched:ghost.go") {
		t.Fatalf("open findings passed without addressal naming the key: %q", out)
	}
	out = callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true,
		"waivers": map[string]string{"untouched:ghost.go": "ghost.go was descoped in review; the declared target set predates the narrowing"}})
	if !strings.Contains(out, "ok validate") {
		t.Fatalf("waived validation pass refused: %q", out)
	}
}

// The verdict binds the diff: a new commit citing the item expires it.
func TestValidateDiffBinding(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "impl-a")
	impl := connectRoot(t, root)
	task := draftID(t, impl, map[string]any{
		"kind": "task", "title": "diff binding", "targets": []string{"feature.go"}})
	full := fullIDOf(t, root, task)
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "round one")
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})
	t.Setenv("SPECTACKLE_AGENT", "val-b")
	val := connectRoot(t, root)
	callText(t, val, "validate", map[string]any{"id": task})
	callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n\nfunc sneaky() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "post-verdict change")
	out := callText(t, impl, "move", map[string]any{"id": task, "to": "archived"})
	if !strings.Contains(out, "stale validation") {
		t.Fatalf("post-verdict commit did not expire the verdict: %q", out)
	}
	callText(t, val, "validate", map[string]any{"id": task})
	callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	out = callText(t, impl, "move", map[string]any{"id": task, "to": "archived"})
	if !strings.Contains(out, "archived") {
		t.Fatalf("re-validation did not reopen the gate: %q", out)
	}
}

// Each computed class fires on a fixture built to trip exactly it and stays
// silent on the clean shape — unit level, no server round trips.
func TestValidateClassFixtures(t *testing.T) {
	vac := vacuousTestLines("x_test.go", []byte(`package x

import "testing"

func TestEmptySubtest(t *testing.T) {
	t.Run("does nothing", func(t *testing.T) {})
	if 1 != 1 {
		t.Fatal("never")
	}
}
`))
	if len(vac) != 1 || !strings.Contains(vac[0], "subtest without assertion") {
		t.Fatalf("empty subtest not flagged: %v", vac)
	}
	clean := vacuousTestLines("y_test.go", []byte(`package y

import "testing"

func TestHealthy(t *testing.T) {
	t.Run("asserts", func(t *testing.T) { t.Log("x"); if false { t.Fatal("no") } })
	if false {
		t.Fatal("no")
	}
}
`))
	for _, l := range clean {
		if strings.Contains(l, "subtest without assertion") {
			t.Fatalf("healthy subtest flagged: %v", clean)
		}
	}
	fake := validateBench(itemStub(), "+func BenchmarkFake(b *testing.B) {\n+\tdoWork()\n+}\n")
	if len(fake) != 1 || !strings.Contains(fake[0], "v fakebench BenchmarkFake") {
		t.Fatalf("fake bench not flagged: %v", fake)
	}
	real := validateBench(itemStub(), "+func BenchmarkReal(b *testing.B) {\n+\tfor i := 0; i < b.N; i++ {\n+\t\tdoWork()\n+\t}\n+}\n")
	for _, l := range real {
		if strings.Contains(l, "fakebench") {
			t.Fatalf("honest bench flagged: %v", real)
		}
	}
}

func itemStub() item.Item { return item.Item{Kind: "task"} }

// The documentation dimension: exported symbols added with zero .md changes
// draws the nodocs finding; touching docs silences it (user directive: the
// solution is complete from ALL aspects, documentation included).
func TestValidateNodocsClass(t *testing.T) {
	noDocs := "+func Exported() {}\ndiff --git a/x.go b/x.go\n"
	found := false
	for _, l := range (&Server{}).validateComputedForTest(noDocs) {
		if strings.Contains(l, "v nodocs") {
			found = true
		}
	}
	if !found {
		t.Fatalf("exported-without-docs not flagged")
	}
	withDocs := "diff --git a/x.go b/x.go\n+func Exported() {}\ndiff --git a/docs/x.md b/docs/x.md\n+documented\n"
	for _, l := range (&Server{}).validateComputedForTest(withDocs) {
		if strings.Contains(l, "v nodocs") {
			t.Fatalf("documented change flagged nodocs")
		}
	}
}

// Merge-mode diff binding (cross-verification breaks-gate repro): a
// post-verdict commit CITING the item must expire the verdict even when the
// primary diff source is the branch merge.
func TestValidateMergeModeDiffBinding(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "impl-a")
	impl := connectRoot(t, root)
	task := draftID(t, impl, map[string]any{
		"kind": "task", "title": "merge mode binding", "targets": []string{"feature.go"}})
	full := fullIDOf(t, root, task)
	branch := "spectackle/" + full
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("checkout", "-q", "-b", branch)
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "implement on branch")
	run("checkout", "-q", "main")
	run("merge", "--no-ff", "-q", "-m", "Merge "+branch, branch)
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})

	t.Setenv("SPECTACKLE_AGENT", "val-b")
	val := connectRoot(t, root)
	out := callText(t, val, "validate", map[string]any{"id": task})
	// The render names the SHORT branch form it grepped with (T-01KYG0ZX);
	// the short form is a prefix of this fixture's full-length branch, so
	// the merge is still found across naming eras.
	if !strings.Contains(out, "d source merge of spectackle/"+shortDisplayID(full)) {
		t.Fatalf("merge source not recovered: %q", out)
	}
	callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	// post-verdict citing commit on main
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n\nfunc sneak() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "post-verdict fix")
	out = callText(t, impl, "move", map[string]any{"id": task, "to": "archived"})
	if !strings.Contains(out, "stale validation") {
		t.Fatalf("merge-mode post-verdict citing commit did not expire the verdict: %q", out)
	}
}

// The reopen counts a round (journaled rnd) and the archive note derives
// from the verdict — the two properties the first battery exercised without
// asserting (cross-verification).
func TestValidateRoundsAndDerivedNote(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "impl-a")
	impl := connectRoot(t, root)
	task := draftID(t, impl, map[string]any{
		"kind": "task", "title": "rounds and notes", "targets": []string{"feature.go", "docs/f.md"}})
	full := fullIDOf(t, root, task)
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "f.md"), []byte("doc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "round one")
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})
	t.Setenv("SPECTACKLE_AGENT", "val-b")
	val := connectRoot(t, root)
	callText(t, val, "validate", map[string]any{"id": task})
	callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": false,
		"findings": "round one misses the guard entirely; add it plus a regression test before the next done"})
	events, err := journal.Read(mustWS(t, root), "")
	if err != nil {
		t.Fatal(err)
	}
	gotRound := false
	for _, e := range events {
		if e.Ev == journal.EvMove && e.ID == full && e.To == item.StateActive && e.Rnd == 1 {
			gotRound = true
		}
	}
	if !gotRound {
		t.Fatalf("reopen did not journal rnd=1")
	}
	// clean round two, archive, note derives from the verdict
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n\nfunc guard() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "round two")
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})
	callText(t, val, "validate", map[string]any{"id": task})
	callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	callText(t, impl, "move", map[string]any{"id": task, "to": "archived", "note": "shipped"})
	events, err = journal.Read(mustWS(t, root), "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.ID == full && e.Ev == journal.EvMove && e.To == item.StateArchived {
			if strings.Contains(e.Note, "validated pass by val-b") && strings.Contains(e.Note, "shipped") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("archive note not derived from the verdict")
	}
}

// Exhausting max_rounds through repeated failing verdicts escalates to
// blocked with the ADR-item — SPX-SWM-007 unchanged through the new path.
func TestValidateEscalationUnchanged(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "impl-a")
	impl := connectRoot(t, root)
	task := draftID(t, impl, map[string]any{
		"kind": "task", "title": "keeps failing validation", "targets": []string{"feature.go"}})
	full := fullIDOf(t, root, task)
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "attempt")
	t.Setenv("SPECTACKLE_AGENT", "val-b")
	val := connectRoot(t, root)
	blocked := false
	for i := 0; i < 4; i++ {
		callText(t, impl, "move", map[string]any{"id": task, "to": "done"})
		callText(t, val, "validate", map[string]any{"id": task})
		out := callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": false,
			"findings": "still incomplete: the guard remains missing and untested after this round of implementation"})
		if strings.Contains(out, "blocked") && strings.Contains(out, "decide") {
			blocked = true
			break
		}
	}
	if !blocked {
		t.Fatalf("repeated failing verdicts never escalated to blocked")
	}
	_ = full
}

func mustWS(t *testing.T, root string) workspace.Root {
	t.Helper()
	ws, err := workspace.Detect(root, root)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// TestAttributionFindsProductionCommitSubject is the test whose absence let the
// diff-binding contract die silently. TestValidateDiffBinding pinned the
// CONTRACT but composed its own commit subject, so when the server's git
// surfaces moved to the short display form the fixture kept producing the old
// format and the test kept passing while attribution matched nothing in the
// field (B-01KYS6Y5NKF42). This asserts the two halves that actually have to
// agree: a subject produced by the production composer is attributable, and a
// records commit is not.
func TestAttributionFindsProductionCommitSubject(t *testing.T) {
	const full = "T-01KYS8DSRBFJKB3RTT14XJ35S6"
	short := shortDisplayID(full)
	if short == full {
		t.Fatalf("fixture ID must have a short form distinct from the full ID; got %q", short)
	}
	// The grep pattern attribution uses must match what the writers produce.
	subj := codeCommitSubject(full, "checkpoint")
	if !strings.Contains(subj, short) {
		t.Errorf("production subject %q does not contain the attribution pattern %q", subj, short)
	}
	// And it must NOT be mistaken for a records commit, which the scan drops.
	if strings.HasPrefix(subj, "spectackle(") {
		t.Errorf("production subject %q would be filtered as a records commit", subj)
	}
	// The full form is a strict prefix relationship, so a subject carrying the
	// FULL id (internal/mcpserver/swarm.go still writes one) stays attributable
	// under the same single grep.
	if !strings.Contains("spectackle "+full+": x", short) {
		t.Errorf("a full-ID subject is not matched by the short pattern %q", short)
	}
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

// A verdict's hash must be a function of the implementation diff only: the
// git-show rendering (commit header, index lines, journal section) and the
// plain git-diff rendering of the same change normalize equal.
func TestNormalizeDiffShowEqualsDiff(t *testing.T) {
	show := "commit abc1234\n\n" +
		"diff --git a/f.go b/f.go\nindex 111..222 100644\n--- a/f.go\n+++ b/f.go\n@@ -1 +1,2 @@\n package f\n+func g() {}\n" +
		"diff --git a/.spectackle/journal.ndjson b/.spectackle/journal.ndjson\nindex 333..444 100644\n--- a/.spectackle/journal.ndjson\n+++ b/.spectackle/journal.ndjson\n@@ -1 +1,2 @@\n x\n+y\n" +
		"[diff truncated]"
	plain := "diff --git a/f.go b/f.go\n--- a/f.go\n+++ b/f.go\n@@ -1 +1,2 @@\n package f\n+func g() {}\n"
	if a, b := normalizeDiff(show), normalizeDiff(plain); a != b || a == "" {
		t.Fatalf("normalized differ:\n%q\n%q", a, b)
	}
	if normalizeDiff("") != "" {
		t.Fatal("empty diff must stay empty")
	}
	it := item.Item{ID: "T-1", Targets: []string{"f.go"}}
	if validateHash(it, show) != validateHash(it, plain) {
		t.Fatal("validateHash not stable across renderings")
	}
}

// A journal-only commit citing the item after the verdict must not expire it.
func TestValidateFreshThroughJournalCommit(t *testing.T) {
	root := requireValidateRoot(t)
	t.Setenv("SPECTACKLE_AGENT", "impl-a")
	impl := connectRoot(t, root)
	task := draftID(t, impl, map[string]any{
		"kind": "task", "title": "fresh through journal", "targets": []string{"feature.go"}})
	full := fullIDOf(t, root, task)
	if err := os.WriteFile(filepath.Join(root, "feature.go"),
		[]byte("package main\n\nfunc feature() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "implement")
	callText(t, impl, "move", map[string]any{"id": task, "to": "done"})
	t.Setenv("SPECTACKLE_AGENT", "val-b")
	val := connectRoot(t, root)
	callText(t, val, "validate", map[string]any{"id": task})
	callText(t, val, "validate", map[string]any{"op": "verdict", "id": task, "pass": true})
	if err := os.WriteFile(filepath.Join(root, ".spectackle", "extra-journal.ndjson"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAs(t, root, full, "journal only")
	out := callText(t, impl, "move", map[string]any{"id": task, "to": "archived"})
	if strings.Contains(out, "stale validation") || !strings.Contains(out, "archived") {
		t.Fatalf("journal-only commit expired the verdict: %q", out)
	}
}

// itemDiff in a linked worktree: plain commits on its branch, then only
// uncommitted edits, then nothing.
func TestItemDiffLinkedWorktree(t *testing.T) {
	root := requireValidateRoot(t)
	wtDir := filepath.Join(t.TempDir(), "wt")
	gitRun(t, root, "worktree", "add", "-q", "-b", "feat", wtDir)
	s, err := New(wtDir)
	if err != nil {
		t.Fatal(err)
	}
	_, src := s.itemDiff("T-01ZZZZZZZZZZZ")
	if !strings.HasPrefix(src, "none (tried:") || !strings.Contains(src, "working tree") {
		t.Fatalf("source = %q", src)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "wip.go"), []byte("package main\n\nfunc wip() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, wtDir, "add", "wip.go")
	d, src := s.itemDiff("T-01ZZZZZZZZZZZ")
	if src != "working tree (uncommitted)" || !strings.Contains(d, "wip.go") {
		t.Fatalf("working tree: src=%q diff=%q", src, d)
	}
	gitRun(t, wtDir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "plain work")
	d, src = s.itemDiff("T-01ZZZZZZZZZZZ")
	if !strings.HasPrefix(src, "branch feat since merge-base ") || !strings.Contains(d, "wip.go") {
		t.Fatalf("branch: src=%q diff=%q", src, d)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "wip.go"), []byte("package main\n\nfunc wip2() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, src = s.itemDiff("T-01ZZZZZZZZZZZ")
	if !strings.Contains(src, "branch feat") || !strings.Contains(src, "working tree (uncommitted)") {
		t.Fatalf("combined: src=%q", src)
	}
}

// Ranging over a positive integer constant cannot be empty.
func TestVacuousRangeConstInt(t *testing.T) {
	cases := []struct {
		name, decl, rng string
		flagged         bool
	}{
		{"literal", "", "100", false},
		{"expr", "", "(2*50)", false},
		{"shift", "", "1<<3", false},
		{"const ident", "const n = 3\n", "n", false},
		{"file const", "", "fileN", false},
		{"zero", "", "0", true},
		{"negative", "", "-1", true},
		{"var", "k := 2\n", "k", true},
		{"slice", "var s []int\n", "s", true},
	}
	for _, c := range cases {
		src := "package x\n\nimport \"testing\"\n\nconst fileN = 4\n\nfunc TestR(t *testing.T) {\n" + c.decl +
			"\tfor range " + c.rng + " {\n\t\tif false {\n\t\t\tt.Fatal(\"x\")\n\t\t}\n\t}\n}\n"
		got := false
		for _, l := range vacuousTestLines("r_test.go", []byte(src)) {
			if strings.Contains(l, "emptiness guard") {
				got = true
			}
		}
		if got != c.flagged {
			t.Errorf("%s: flagged=%v want %v", c.name, got, c.flagged)
		}
	}
}
