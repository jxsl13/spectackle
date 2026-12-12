package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/jxsl13/spectackle/internal/graph"
	"github.com/jxsl13/spectackle/internal/store"
	"github.com/jxsl13/spectackle/internal/workspace"
)

// TestResolveTypedCallsChainedSelector reproduces the design doc's exit
// criterion in miniature: a call through a chained selector (s.d.Sweep(),
// s.d being a *b.D field) is invisible to GoParser's syntactic callEdges
// (only a plain x.Sel() call resolves there) but must be found by the
// go/types upgrade pass, which flattens the field hop to the concrete
// method regardless of how it is spelled in source.
func TestResolveTypedCallsChainedSelector(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")
	writeFile(t, root, "a/a.go", `package a

import "example.com/m/b"

type S struct {
	d *b.D
}

func (s *S) Run() {
	s.d.Sweep()
}
`)
	writeFile(t, root, "b/b.go", `package b

type D struct{}

func (d *D) Sweep() {}
`)

	g := graph.NewMem()
	if _, err := newTestIndexer(g).IndexAll(context.Background(), root); err != nil {
		t.Fatalf("IndexAll: %v", err)
	}

	// Sanity: the syntactic pass alone must NOT have found this edge — that
	// is exactly the gap this pass exists to close (design doc §1).
	before := g.Neighbors("go:a.S.Run", graph.Out, []graph.EdgeKind{graph.ECall})
	for _, e := range before {
		if e.Dst == "go:b.D.Sweep" {
			t.Fatalf("go:a.S.Run -> go:b.D.Sweep already present before ResolveTypedCalls; test no longer exercises the gap")
		}
	}

	added, err := ResolveTypedCalls(context.Background(), g, root, nil)
	if err != nil {
		t.Fatalf("ResolveTypedCalls: %v", err)
	}
	if added == 0 {
		t.Fatalf("ResolveTypedCalls added 0 edges, want >= 1")
	}

	edges := g.Neighbors("go:a.S.Run", graph.Out, []graph.EdgeKind{graph.ECall})
	found := false
	for _, e := range edges {
		if e.Dst == "go:b.D.Sweep" {
			found = true
			if e.File != "a/a.go" {
				t.Errorf("edge File = %q, want a/a.go", e.File)
			}
			if e.Line != 10 {
				t.Errorf("edge Line = %d, want 10", e.Line)
			}
		}
	}
	if !found {
		t.Fatalf("Neighbors(go:a.S.Run, Out, ECall) = %+v, missing go:b.D.Sweep", edges)
	}
}

// TestResolveTypedCallsDeterministic runs the pass twice over the same
// graph: the second run must add zero new edges. memGraph.Upsert appends
// rather than replaces, so ResolveTypedCalls itself is responsible for
// deduping against edges a prior run already added.
func TestResolveTypedCallsDeterministic(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")
	writeFile(t, root, "a/a.go", `package a

import "example.com/m/b"

type S struct {
	d *b.D
}

func (s *S) Run() {
	s.d.Sweep()
	s.d.Sweep() // duplicate call site: still one edge
}
`)
	writeFile(t, root, "b/b.go", `package b

type D struct{}

func (d *D) Sweep() {}
`)

	g := graph.NewMem()
	if _, err := newTestIndexer(g).IndexAll(context.Background(), root); err != nil {
		t.Fatalf("IndexAll: %v", err)
	}

	first, err := ResolveTypedCalls(context.Background(), g, root, nil)
	if err != nil {
		t.Fatalf("ResolveTypedCalls (1st): %v", err)
	}
	if first == 0 {
		t.Fatalf("first run added 0 edges, want >= 1")
	}

	second, err := ResolveTypedCalls(context.Background(), g, root, nil)
	if err != nil {
		t.Fatalf("ResolveTypedCalls (2nd): %v", err)
	}
	if second != 0 {
		t.Errorf("second run added %d edges, want 0 (dedupe against existing graph state)", second)
	}

	edges := g.Neighbors("go:a.S.Run", graph.Out, []graph.EdgeKind{graph.ECall})
	n := 0
	for _, e := range edges {
		if e.Dst == "go:b.D.Sweep" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("go:a.S.Run -> go:b.D.Sweep appears %d times, want exactly 1 (in-pass + cross-run dedupe)", n)
	}
}

// TestResolveTypedCallsCacheHitSkipsLoad is the module-hash cache's proof:
// with a store and an unchanged tree, a second ResolveTypedCalls call must
// reproduce the first call's result WITHOUT ever invoking packages.Load
// again. Comparing timings would be flaky and comparing "still succeeds
// after go.mod gets corrupted" wouldn't isolate the cache (the cache key
// itself is derived from go.mod's contents, so corrupting it changes the key
// and would force a real reload). Instead this stubs the package-level
// loadPackages var — swapped in only for the second call — to unconditionally
// fail; the second call succeeding proves loadPackages was never called.
func TestResolveTypedCallsCacheHitSkipsLoad(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")
	writeFile(t, root, "a/a.go", `package a

import "example.com/m/b"

type S struct {
	d *b.D
}

func (s *S) Run() {
	s.d.Sweep()
}
`)
	writeFile(t, root, "b/b.go", `package b

type D struct{}

func (d *D) Sweep() {}
`)

	s := store.NewMem()
	ctx := context.Background()

	// First call: real loadPackages, populates the cache on success.
	g1 := graph.NewMem()
	if _, err := newTestIndexer(g1).IndexAll(ctx, root); err != nil {
		t.Fatalf("IndexAll (1st): %v", err)
	}
	first, err := ResolveTypedCalls(ctx, g1, root, s)
	if err != nil {
		t.Fatalf("ResolveTypedCalls (1st, cold cache): %v", err)
	}
	if first == 0 {
		t.Fatalf("first run added 0 edges, want >= 1")
	}

	// Sentinel: swap loadPackages with a stub that always fails. If the
	// second call reaches it at all, the test fails with this exact error --
	// making a cache miss (i.e. "the cache didn't work") unmistakable in the
	// failure message rather than merely inferred from a mismatched count.
	loadFailed := errors.New("sentinel: loadPackages must not be called on a cache hit")
	prev := loadPackages
	loadPackages = func(cfg *packages.Config, patterns ...string) ([]*packages.Package, error) {
		return nil, loadFailed
	}
	defer func() { loadPackages = prev }()

	// Second call: same tree (same module hash key), fresh graph, same store.
	// A cache hit decodes the cached edge list and applies it directly.
	g2 := graph.NewMem()
	if _, err := newTestIndexer(g2).IndexAll(ctx, root); err != nil {
		t.Fatalf("IndexAll (2nd): %v", err)
	}
	second, err := ResolveTypedCalls(ctx, g2, root, s)
	if err != nil {
		t.Fatalf("ResolveTypedCalls (2nd, should be a cache hit): %v", err)
	}
	if second != first {
		t.Errorf("second run (cache hit) added %d edges, want %d (same as cold run)", second, first)
	}

	edges := g2.Neighbors("go:a.S.Run", graph.Out, []graph.EdgeKind{graph.ECall})
	found := false
	for _, e := range edges {
		if e.Dst == "go:b.D.Sweep" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Neighbors(go:a.S.Run, Out, ECall) on the cache-hit graph = %+v, missing go:b.D.Sweep", edges)
	}
}

// TestModuleHashKeyNestedGitBoundary proves that a .go file under a nested
// git boundary (a linked worktree, submodule, or nested clone) does not
// affect the computed module hash key. The hash key must mirror IndexAll's
// walk, which skips nested git boundaries entirely so they never contribute
// to the cache key — this ensures a cache hit remains valid even if such
// foreign subdirectories change.
func TestModuleHashKeyNestedGitBoundary(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")
	writeFile(t, root, "main.go", `package main

func main() {}
`)

	// First hash: base tree with just main.go
	hash1, err := moduleHashKey(root)
	if err != nil {
		t.Fatalf("moduleHashKey (before nested boundary): %v", err)
	}

	// Create a nested git boundary: a directory with a .git file
	// (simulating a linked worktree or submodule, which have a .git FILE
	// with "gitdir: ..." content, not a .git DIRECTORY).
	nestedDir := filepath.Join(root, "nested")
	if err := os.Mkdir(nestedDir, 0755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	writeFile(t, nestedDir, ".git", "gitdir: /elsewhere/git\n")
	writeFile(t, nestedDir, "nested.go", `package nested

func Nested() {}
`)

	// Second hash: tree with the nested boundary and its .go file
	hash2, err := moduleHashKey(root)
	if err != nil {
		t.Fatalf("moduleHashKey (after nested boundary): %v", err)
	}

	// The hashes must be identical: the walk must have skipped the nested
	// boundary entirely, so nested.go never contributed to the key.
	if hash1 != hash2 {
		t.Errorf("module hash key changed after adding nested git boundary: %x -> %x", hash1, hash2)
	}

	// Sanity: verify that the nested boundary is actually detected as such.
	if !workspace.IsNestedGitBoundary(nestedDir) {
		t.Errorf("IsNestedGitBoundary(%s) = false, want true", nestedDir)
	}
}

// TestTypedCallEdgesClosureVarAndGenericInstantiation is the typed pass's
// half of the two fixture-derived gaps (scratchpad findings/go.md, copied
// from gap-go/sample.go): a package-level closure var body (`var Multiplier
// = func(x int) int { return Add(x, x) }`) and an explicit generic
// instantiation call (`Sum[int](...)`) must both be found by the go/types
// -backed typedCallEdges. This calls typedCallEdges directly against a
// loaded package rather than going through the combined IndexAll +
// ResolveTypedCalls pipeline, so a syntactic-pass hit (GoParser now finds
// both shapes too) can never mask a typed-pass miss here.
func TestTypedCallEdgesClosureVarAndGenericInstantiation(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")
	writeFile(t, root, "shapes/sample.go", `package shapes

var Multiplier = func(x int) int {
	return Add(x, x)
}

func Add(a, b int) int {
	return a + b
}

func Sum[T int | float64](vs []T) T {
	var total T
	for _, v := range vs {
		total += v
	}
	return total
}

func Run() int {
	total := Sum[int]([]int{1, 2, 3})
	return total + Add(1, 2)
}
`)

	cfg := &packages.Config{
		Dir:  root,
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo,
	}
	pkgs, err := loadPackages(cfg, "./...")
	if err != nil {
		t.Fatalf("packages.Load: %v", err)
	}
	if len(pkgs) != 1 || len(pkgs[0].Syntax) != 1 {
		t.Fatalf("packages.Load: got %d package(s), want 1 with 1 file", len(pkgs))
	}
	p := pkgs[0]
	for _, e := range p.Errors {
		t.Fatalf("package error: %v", e)
	}

	edges := typedCallEdges(p.Fset, p.TypesInfo, p.Syntax[0], "shapes/sample.go")
	bySrc := map[graph.NodeID][]graph.Edge{}
	for _, e := range edges {
		bySrc[e.Src] = append(bySrc[e.Src], e)
	}

	multDsts := map[graph.NodeID]bool{}
	for _, e := range bySrc["go:shapes.Multiplier"] {
		multDsts[e.Dst] = true
	}
	if !multDsts["go:shapes.Add"] {
		t.Errorf("typedCallEdges: Multiplier edges = %v, want go:shapes.Add present", multDsts)
	}

	runDsts := map[graph.NodeID]bool{}
	for _, e := range bySrc["go:shapes.Run"] {
		runDsts[e.Dst] = true
	}
	if !runDsts["go:shapes.Sum"] {
		t.Errorf("typedCallEdges: Run edges = %v, want go:shapes.Sum present", runDsts)
	}
	if !runDsts["go:shapes.Add"] {
		t.Errorf("typedCallEdges: Run edges = %v, want go:shapes.Add present", runDsts)
	}
}

// TestResolveTypedCallsRepo is the design doc's real-world regression test
// (§4/§1): the actual spectackle repo has s.cd.Sweep() in
// internal/mcpserver/swarm.go, a chained selector through a *coord.DB field,
// which the syntactic pass silently drops. Skipped under -short because it
// type-checks the whole repo module.
func TestResolveTypedCallsRepo(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks the whole repo module; skipped under -short")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "go.mod")); statErr != nil {
		t.Skipf("repo root not found at %s: %v", root, statErr)
	}

	g := graph.NewMem()
	if _, err := newTestIndexer(g).IndexAll(context.Background(), root); err != nil {
		t.Fatalf("IndexAll: %v", err)
	}

	added, err := ResolveTypedCalls(context.Background(), g, root, nil)
	if err != nil {
		t.Fatalf("ResolveTypedCalls: %v", err)
	}
	t.Logf("ResolveTypedCalls added %d edges over the repo", added)

	edges := g.Neighbors("go:coord.DB.Sweep", graph.In, []graph.EdgeKind{graph.ECall})
	found := false
	for _, e := range edges {
		if e.Src == "go:mcpserver.Server.preCall" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Neighbors(go:coord.DB.Sweep, In, ECall) = %+v, missing go:mcpserver.Server.preCall", edges)
	}
}

// TestResolveTypedCallsInvalidatesOnPassVersion is B-0007's second half: the
// typed pass has its own whole-module cache, so an upgrade that resolves a
// callee it used to miss (T-0125) would otherwise replay the pre-upgrade
// edge list forever on an unchanged tree. Mirror image of
// TestResolveTypedCallsCacheHitSkipsLoad: there the sentinel must NOT be
// reached, here it MUST be, because a bumped version has to miss.
func TestResolveTypedCallsInvalidatesOnPassVersion(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")
	writeFile(t, root, "a/a.go", `package a

func Caller() { Callee() }

func Callee() {}
`)

	s := store.NewMem()
	ctx := context.Background()

	g1 := graph.NewMem()
	if _, err := newTestIndexer(g1).IndexAll(ctx, root); err != nil {
		t.Fatalf("IndexAll (1st): %v", err)
	}
	if _, err := ResolveTypedCalls(ctx, g1, root, s); err != nil {
		t.Fatalf("ResolveTypedCalls (cold): %v", err)
	}

	// stand in the next build's pass version, leaving the tree untouched.
	prevVer := typedPassCacheVersion
	typedPassCacheVersion = prevVer + "-upgraded"
	defer func() { typedPassCacheVersion = prevVer }()

	reached := errors.New("sentinel: loadPackages reached")
	prevLoad := loadPackages
	loadPackages = func(cfg *packages.Config, patterns ...string) ([]*packages.Package, error) {
		return nil, reached
	}
	defer func() { loadPackages = prevLoad }()

	g2 := graph.NewMem()
	if _, err := newTestIndexer(g2).IndexAll(ctx, root); err != nil {
		t.Fatalf("IndexAll (2nd): %v", err)
	}
	_, err := ResolveTypedCalls(ctx, g2, root, s)
	if !errors.Is(err, reached) {
		t.Fatalf("an upgraded pass version must miss the module cache and recompute; got err = %v", err)
	}
}

// TestResolveTypedCallsNoGoModSkipsCleanly (issue 28): a root with no go.mod
// (a CUDA/asm-only tree, or any non-Go fixture) must report success with
// zero edges, not a synthetic "directory prefix . does not contain main
// module" error. Before this guard, packages.Load ran anyway and produced
// exactly that pseudo-package error, indistinguishable from a genuine
// toolchain-mismatch degradation to a caller that only sees "the pass
// errored" — which would have made every non-Go fixture (most of
// internal/mcpserver's tests) look "degraded" once state/check started
// surfacing TypedPassError.
func TestResolveTypedCallsNoGoModSkipsCleanly(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "demo.go", "package demo\n\nfunc F() {}\n")

	g := graph.NewMem()
	if _, err := newTestIndexer(g).IndexAll(context.Background(), root); err != nil {
		t.Fatalf("IndexAll: %v", err)
	}
	added, err := ResolveTypedCalls(context.Background(), g, root, nil)
	if err != nil {
		t.Fatalf("ResolveTypedCalls with no go.mod: %v, want nil (nothing to type-check)", err)
	}
	if added != 0 {
		t.Fatalf("ResolveTypedCalls with no go.mod added %d edges, want 0", added)
	}
}

// TestResolveTypedCallsPackageErrorsCarryCount forces the per-package-errors
// branch (the shape a Go-version toolchain mismatch takes in the field —
// packages.Load itself succeeds, but each affected package's own Errors is
// populated, e.g. "go.mod requires go >= X (running go Y)" naming both
// versions) via the same loadPackages stub seam the cache tests use, since
// reproducing a real toolchain mismatch would need a second Go SDK on the
// test machine. It pins the two things issue 28's fix needs from this path:
// the returned error is a *TypedPassError, and Packages counts DISTINCT
// packages with errors, not the raw error count (one package below reports
// two errors, so a naive count would read 2, not 1).
func TestResolveTypedCallsPackageErrorsCarryCount(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")

	badPkgs := []*packages.Package{
		{Name: "good"},
		{Name: "bad1", Errors: []packages.Error{
			{Msg: "go.mod requires go >= 1.99.0 (running go 1.25.0)"},
		}},
		{Name: "bad2", Errors: []packages.Error{
			{Msg: "go.mod requires go >= 1.99.0 (running go 1.25.0)"},
			{Msg: "undefined: someSymbol"},
		}},
	}
	prev := loadPackages
	loadPackages = func(cfg *packages.Config, patterns ...string) ([]*packages.Package, error) {
		return badPkgs, nil
	}
	defer func() { loadPackages = prev }()

	g := graph.NewMem()
	_, err := ResolveTypedCalls(context.Background(), g, root, nil)
	if err == nil {
		t.Fatalf("ResolveTypedCalls: want an error when packages report load errors, got nil")
	}
	var tpErr *TypedPassError
	if !errors.As(err, &tpErr) {
		t.Fatalf("ResolveTypedCalls error = %v (%T), want a *TypedPassError", err, err)
	}
	if tpErr.Packages != 2 {
		t.Errorf("TypedPassError.Packages = %d, want 2 (bad1 and bad2 — good must not count, and bad2's two errors must not double-count its one package)", tpErr.Packages)
	}
	if !strings.Contains(tpErr.Error(), "go.mod requires go >=") {
		t.Errorf("TypedPassError.Error() = %q, missing the example cause text (both Go versions, per issue 28's field report)", tpErr.Error())
	}
}

// TestModuleHashKeyCoversPassVersion pins the mechanism the test above
// exercises behaviorally: same tree, different pass version, different key.
func TestModuleHashKeyCoversPassVersion(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")
	writeFile(t, root, "a/a.go", "package a\n\nfunc A() {}\n")

	before, err := moduleHashKey(root)
	if err != nil {
		t.Fatal(err)
	}
	prev := typedPassCacheVersion
	typedPassCacheVersion = prev + "-upgraded"
	defer func() { typedPassCacheVersion = prev }()

	after, err := moduleHashKey(root)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("module cache key ignored the typed-pass version: an upgraded pass would reuse stale edges")
	}
}

func TestGoVersionGate(t *testing.T) {
	cases := []struct {
		name    string
		gomod   string // "" with write=false means no go.mod
		write   bool
		built   string
		skip    bool
		wantSub []string
	}{
		{"newer module skips", "module m\n\ngo 1.99\n", true, "go1.25.0", true, []string{"go1.99", "go1.25.0", "rebuild with"}},
		{"equal proceeds", "module m\n\ngo 1.25.0\n", true, "go1.25.0", false, nil},
		{"older proceeds", "module m\n\ngo 1.21\n", true, "go1.25.0", false, nil},
		{"build suffix stripped", "module m\n\ngo 1.25\n", true, "go1.25.0 X:foo", false, nil},
		{"missing go line proceeds", "module m\n", true, "go1.25.0", false, nil},
		{"missing go.mod proceeds", "", false, "go1.25.0", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.write {
				if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(tc.gomod), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			msg, skip := goVersionGate(dir, tc.built)
			if skip != tc.skip {
				t.Fatalf("skip = %v (%q), want %v", skip, msg, tc.skip)
			}
			for _, sub := range tc.wantSub {
				if !strings.Contains(msg, sub) {
					t.Errorf("message %q missing %q", msg, sub)
				}
			}
		})
	}
}
