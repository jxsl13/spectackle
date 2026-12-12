package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"go/version"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/jxsl13/spectackle/internal/graph"
	"github.com/jxsl13/spectackle/internal/ids"
	"github.com/jxsl13/spectackle/internal/store"
	"github.com/jxsl13/spectackle/internal/workspace"
)

// loadPackages is packages.Load, indirected through a package-level var so
// tests can stub it out and prove a module-hash cache hit never invokes the
// (10-100x slower) type-checking pass at all.
var loadPackages = packages.Load

// typedCallsCacheKey is the store.Entry.Path under which the whole-module
// resolved-edge cache lives — a sentinel, not a real source path, so it can
// never collide with a parseCached entry (those are always real repo-relative
// file paths).
const typedCallsCacheKey = "__typedcalls__"

// typedPassCacheVersion discriminates cached typed-call edge lists the same
// way a parser's CacheVersion discriminates parse blobs. BUMP IT whenever
// this pass resolves a callee it used to miss (or stops emitting one):
// without it, a module whose sources did not change replays the pre-upgrade
// edge list forever (B-0007). T-0125 (closure-var bodies and explicit
// generic instantiation) is exactly such a change.
// (a var, not a const, for the same reason loadPackages is: a test has to be
// able to stand in a different build's value to prove invalidation.)
var typedPassCacheVersion = "typed-2"

// ResolveTypedCalls is the go/types-based call-edge upgrade pass (M3 slice
// 1, docs/design-go-types-calls.md). It loads and type-checks the Go module
// rooted at root with golang.org/x/tools/go/packages, resolves every
// *ast.CallExpr's callee through *types.Info (which flattens chained and
// embedded selectors — s.cd.Sweep() — to the concrete method regardless of
// how many field hops sit in between), and adds any ECall edge the fast
// syntactic pass in GoParser.callEdges missed or mis-minted.
//
// This is a two-tier upgrade, not a replacement (design doc §4): it never
// removes or duplicates edges the syntactic pass already produced. It is
// intended to run once per IndexAll, not per file change — packages.Load
// type-checks the whole module and is 10-100x slower than a bare
// go/parser.ParseFile per file.
//
// An edge is added only when both endpoints already exist as nodes in g
// (mirroring the syntactic pass's dangling-edge pruning), the edge is not a
// self-loop, and it is not already present — either newly discovered earlier
// in this same pass, or already an ECall edge out of the same source node
// from a prior run (memGraph.Upsert appends rather than replaces, so callers
// running ResolveTypedCalls repeatedly must not re-add the same edge).
//
// ID minting mirrors GoParser/ids exactly: go:<pkg>.<recv>.<name> (recv
// omitted for a plain function), pkg = fn.Pkg().Name() — the declaring
// package's source name, not its import path — so resolved edges land on
// the very same node IDs the syntactic pass and every other tool already
// key on.
//
// A call resolving into the cgo pseudo-package (import "C") is skipped: that
// boundary is owned by resolve.CgoResolver. In practice cmd/cgo rewrites
// C.foo(...) call sites to a wrapped identifier before go/types ever sees
// them, so this rarely fires; it is kept as a defensive, explicit guard
// rather than relying on that incidentally.
//
// Interface-typed call sites resolve to the interface method node itself
// (not to every implementer) — whole-program Implements-closure resolution
// is out of scope for this slice (design doc §3, "Interface dispatch").
//
// packages.Load failures (a broken module, a bad build) and any non-empty
// Package.Errors are returned as a *TypedPassError; the caller (the
// BuildGraph orchestrator, internal/mcpserver) treats a failed upgrade pass
// as non-fatal to the syntactic index it already has — but see
// TypedPassError's doc comment for why the failure must not stop there
// (issue 28).
//
// s is the same content-hash store the syntactic pass uses to skip
// re-parsing unchanged files (design doc §Performance, mitigation (c)); a nil
// s reproduces the pre-cache behavior exactly (always packages.Load, never
// cached). When s is non-nil, ResolveTypedCalls first computes a module hash
// key — sha256 over go.mod's contents plus every tracked .go file's
// (relpath, sha256(contents)) pair, walked the same way IndexAll walks the
// tree (same ignoreDirs) — and looks it up under the sentinel path
// typedCallsCacheKey. A hit decodes the cached edge list and applies it
// through the exact same node-existence/self-loop/dedupe gate a fresh
// packages.Load result goes through, so packages.Load is never called on a
// cache hit. A miss runs the full type-checking pass as before and, on
// success, best-effort Puts the resulting edge list back under that key —
// a cache-write failure must never fail the pass.
//
// TypedPassError is what a failed pass returns. Before issue 28 this was a
// plain fmt.Errorf: BuildGraph logged it and moved on, so a resident server
// driven over stdio/HTTP (or the `call` subcommand) never learned the graph
// it just got "ok" back from has zero typed call edges — exactly the
// capability the server's own instructions cite as the reason to prefer
// `get depth` over a shell search (cross-language impact radius, what-calls-
// X). TypedPassError implements error so ResolveTypedCalls' signature is
// unchanged for existing callers, but carries the fields a caller needs to
// turn "the pass errored" into a real record instead of re-parsing Error()'s
// text: Packages, so state/check can name how much of the module is
// affected without guessing from a string.
type TypedPassError struct {
	// Packages is the number of packages that individually failed to load or
	// type-check. It is 0 when the whole-module load itself failed before any
	// per-package breakdown existed (e.g. packages.Load's own driver command
	// erroring) — there is no count to report in that case, only the cause.
	Packages int
	msg      string
	cause    error // wrapped for errors.Is/As; nil when there is no single underlying error to unwrap (the per-package-errors case joins several).
}

func (e *TypedPassError) Error() string { return e.msg }
func (e *TypedPassError) Unwrap() error { return e.cause }

func ResolveTypedCalls(ctx context.Context, g graph.Graph, root string, s store.Store) (int, error) {
	// No go.mod at root: there is no Go module for this pass to type-check
	// (a CUDA/asm-only tree, or any non-Go fixture) — not a degradation, just
	// not applicable. Without this guard, packages.Load still runs and hands
	// back a single synthetic package whose Errors says "directory prefix .
	// does not contain main module", which is indistinguishable from a real
	// failure (issue 28) to a caller that only sees "the pass errored". Treat
	// "nothing to do" as success-with-zero instead of manufacturing a cause.
	if _, statErr := os.Stat(filepath.Join(root, "go.mod")); statErr != nil {
		return 0, nil
	}

	// A module declaring a newer language version than this binary's
	// go/types can check fails every package individually; report the one
	// actionable cause instead and skip the load.
	if msg, skip := goVersionGate(root, runtime.Version()); skip {
		return 0, &TypedPassError{msg: msg}
	}

	var key [32]byte
	cacheable := false
	if s != nil {
		if k, hashErr := moduleHashKey(root); hashErr == nil {
			key = k
			cacheable = true
		}
		// hashErr != nil (e.g. no go.mod, unreadable tree): fall through and
		// run uncached this call, same as s == nil.
	}

	if cacheable {
		if e, ok := s.Get(typedCallsCacheKey, key); ok {
			var cached []graph.Edge
			if decErr := gob.NewDecoder(bytes.NewReader(e.Blob)).Decode(&cached); decErr == nil {
				added := applyEdges(g, cached)
				return len(added), nil
			}
			// corrupt/incompatible blob: fall through and recompute.
		}
	}

	cfg := &packages.Config{
		Context: ctx,
		Dir:     root,
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo,
	}
	pkgs, err := loadPackages(cfg, "./...")
	if err != nil {
		return 0, &TypedPassError{
			msg:   fmt.Sprintf("typespass: load %s: %v", root, err),
			cause: err,
		}
	}
	// affected counts distinct packages that reported at least one error —
	// the number a caller needs ("how much of the module is unresolved"),
	// as opposed to loadErrs below, which counts individual error messages
	// and can run higher than the package count (e.g. a package with both an
	// import and a type error).
	var loadErrs []string
	affected := 0
	for _, p := range pkgs {
		if len(p.Errors) > 0 {
			affected++
		}
		for _, e := range p.Errors {
			loadErrs = append(loadErrs, e.Error())
		}
	}
	if len(loadErrs) > 0 {
		return 0, &TypedPassError{
			Packages: affected,
			msg:      fmt.Sprintf("typespass: %d package error(s) loading %s, e.g. %s", len(loadErrs), root, loadErrs[0]),
		}
	}

	var candidates []graph.Edge
	for _, p := range pkgs {
		if p.TypesInfo == nil {
			continue
		}
		for _, f := range p.Syntax {
			abs := p.Fset.Position(f.Package).Filename
			rel, relErr := filepath.Rel(root, abs)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				// out-of-tree / synthetic file (e.g. a cgo preprocessing temp
				// file whose //line directives point outside root): nothing
				// in it can be a node GoParser minted, skip it.
				continue
			}
			rel = filepath.ToSlash(rel)
			candidates = append(candidates, typedCallEdges(p.Fset, p.TypesInfo, f, rel)...)
		}
	}

	added := applyEdges(g, candidates)

	if cacheable {
		var buf bytes.Buffer
		if encErr := gob.NewEncoder(&buf).Encode(added); encErr == nil {
			_ = s.Put(store.Entry{Path: typedCallsCacheKey, Hash: key, Blob: buf.Bytes()})
		}
	}

	return len(added), nil
}

// applyEdges runs candidate edges through the existing-dedupe-and-add gate
// (node-existence, self-loop, in-pass dedupe, and cross-run dedupe against
// ECall edges already out of the same src in g) and upserts the survivors
// into g. It is the single choke point both a fresh packages.Load result and
// a decoded module-hash cache hit go through, so a cache hit is exactly as
// safe to replay against a graph as a live computation — including against a
// fresh graph built from the same source tree, or a graph that already has
// some of these edges from a prior run.
func applyEdges(g graph.Graph, candidates []graph.Edge) []graph.Edge {
	// existing[src] lazily caches the set of dst IDs already reachable via an
	// ECall edge out of src, so a repeated call over an already-upgraded
	// graph adds nothing (determinism, see ResolveTypedCalls doc comment).
	existing := map[graph.NodeID]map[graph.NodeID]bool{}
	hasEdge := func(src, dst graph.NodeID) bool {
		m, ok := existing[src]
		if !ok {
			m = map[graph.NodeID]bool{}
			for _, e := range g.Neighbors(src, graph.Out, []graph.EdgeKind{graph.ECall}) {
				m[e.Dst] = true
			}
			existing[src] = m
		}
		return m[dst]
	}

	type pair struct{ src, dst graph.NodeID }
	seen := map[pair]bool{}
	var newEdges []graph.Edge
	for _, e := range candidates {
		if _, ok := g.Node(e.Src); !ok {
			continue
		}
		if _, ok := g.Node(e.Dst); !ok {
			continue
		}
		if e.Src == e.Dst {
			continue
		}
		key := pair{e.Src, e.Dst}
		if seen[key] || hasEdge(e.Src, e.Dst) {
			continue
		}
		seen[key] = true
		newEdges = append(newEdges, e)
	}

	if len(newEdges) > 0 {
		g.Upsert(nil, newEdges)
	}
	return newEdges
}

// moduleHashKey computes the cache key for the whole module rooted at root:
// sha256 over go.mod's raw contents followed by every tracked .go file's
// (repo-relative slash path, sha256(contents)) pair, in sorted path order.
// The walk mirrors indexer.go's IndexAll exactly: it skips (a) built-in
// ignoreDirs by name and (b) any nested git boundary via workspace.IsNestedGitBoundary
// (linked worktrees, submodules, nested clones), guarded identically so neither fires
// on the walk root itself. The key changes whenever anything packages.Load could see
// changes — a new/removed file, an edited file, or an edited go.mod (module path, Go
// version, require/replace directives all affect type-checking).
func moduleHashKey(root string) ([32]byte, error) {
	modBytes, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return [32]byte{}, err
	}

	var files []string
	walkErr := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if ignoreDirs[d.Name()] {
				return filepath.SkipDir
			}
			// any nested git boundary (linked worktree, submodule, or nested
			// clone) is foreign territory — this must mirror IndexAll's skip
			// (see indexer.go's IndexAll walk).
			if p != root && workspace.IsNestedGitBoundary(p) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.ToLower(filepath.Ext(p)) != ".go" {
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return relErr
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if walkErr != nil {
		return [32]byte{}, walkErr
	}
	sort.Strings(files)

	h := sha256.New()
	// pass identity first: an upgraded pass must miss the entries an older
	// build wrote for the very same sources (B-0007).
	h.Write([]byte(typedPassCacheVersion))
	h.Write([]byte{0})
	h.Write(modBytes)
	for _, rel := range files {
		src, rdErr := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if rdErr != nil {
			return [32]byte{}, rdErr
		}
		fh := sha256.Sum256(src)
		h.Write([]byte(rel))
		h.Write(fh[:])
	}

	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

// typedCallEdges walks one type-checked file's top-level func/method
// declarations and emits a candidate ECall edge for every CallExpr whose
// callee resolves to a *types.Func. Candidates are not yet filtered against
// the graph or deduped against prior runs — the caller does that once, using
// the same pair across every file so a call site's duplicate within one decl
// still collapses to a single edge (mirrors GoParser.callEdges' per-src
// `seen` set).
func typedCallEdges(fset *token.FileSet, info *types.Info, f *ast.File, rel string) []graph.Edge {
	var edges []graph.Edge
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body == nil {
				continue
			}
			obj, _ := info.Defs[d.Name].(*types.Func)
			if obj == nil {
				continue
			}
			src := funcID(obj)
			if src == "" {
				continue
			}
			edges = append(edges, callBodyEdges(fset, info, d.Body, src, rel)...)
		case *ast.GenDecl:
			// A package-level `var F = func(...) {...}` closure: its body is
			// otherwise never walked for call edges (only *ast.FuncDecl
			// bodies were), so attribute any calls inside the initializer
			// func literal to the var's own node here (mirrors
			// GoParser.callEdges' handling of the same shape).
			if d.Tok != token.VAR {
				continue
			}
			for _, sp := range d.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, nm := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					lit, ok := vs.Values[i].(*ast.FuncLit)
					if !ok {
						continue
					}
					obj, _ := info.Defs[nm].(*types.Var)
					if obj == nil {
						continue
					}
					src := varID(obj)
					if src == "" {
						continue
					}
					edges = append(edges, callBodyEdges(fset, info, lit.Body, src, rel)...)
				}
			}
		}
	}
	return edges
}

// callBodyEdges walks one function/closure body and emits a candidate ECall
// edge, attributed to src, for every CallExpr whose callee resolves to a
// *types.Func. Shared by typedCallEdges' *ast.FuncDecl and ValueSpec
// func-literal cases so both go through identical cgo-skip, self-loop, and
// per-src dedupe handling.
func callBodyEdges(fset *token.FileSet, info *types.Info, body *ast.BlockStmt, src graph.NodeID, rel string) []graph.Edge {
	if body == nil {
		return nil
	}
	var edges []graph.Edge
	seen := map[graph.NodeID]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fn := calleeFunc(info, call)
		if fn == nil || fn.Pkg() == nil || isCgoPkg(fn.Pkg()) {
			return true
		}
		dst := funcID(fn)
		if dst == "" || dst == src || seen[dst] {
			return true
		}
		seen[dst] = true
		edges = append(edges, graph.Edge{
			Src: src, Dst: dst, Kind: graph.ECall,
			File: rel, Line: fset.Position(call.Pos()).Line,
		})
		return true
	})
	return edges
}

// calleeFunc resolves a CallExpr's callee to the *types.Func it denotes, or
// nil if it isn't a (possibly indirected) reference to exactly one function
// or method. A selector call resolves through Selections first — that map
// already flattens embedding and pointer/value receivers to the concrete
// method regardless of how many field hops the source spells out (s.cd.Sweep
// resolves the same as cd.Sweep would) — and falls back to Uses for a
// qualified identifier (pkgalias.Func).
func calleeFunc(info *types.Info, call *ast.CallExpr) *types.Func {
	// Explicit generic instantiation (Foo[T](args) / Foo[T, U](args)) wraps
	// the callee in an *ast.IndexExpr/*ast.IndexListExpr; unwrap to the
	// underlying callee expression before resolving. Implicit instantiation
	// (bare Foo(args), inferred type args) never wraps call.Fun and is
	// unaffected.
	fnExpr := call.Fun
	switch idx := fnExpr.(type) {
	case *ast.IndexExpr:
		fnExpr = idx.X
	case *ast.IndexListExpr:
		fnExpr = idx.X
	}
	var obj types.Object
	switch fn := fnExpr.(type) {
	case *ast.Ident:
		obj = info.Uses[fn]
	case *ast.SelectorExpr:
		if sel, ok := info.Selections[fn]; ok {
			obj = sel.Obj()
		} else {
			obj = info.Uses[fn.Sel]
		}
	default:
		return nil
	}
	fn, _ := obj.(*types.Func)
	return fn
}

// isCgoPkg reports whether pkg is the cgo pseudo-package boundary: either
// the literal synthetic "C" package go/types builds per C.<ident>
// reference, or a generated runtime/cgo-style support package whose path
// ends in "/cgo". resolve.CgoResolver owns edges across this boundary.
func isCgoPkg(pkg *types.Package) bool {
	return pkg.Name() == "C" || strings.HasSuffix(pkg.Path(), "/cgo")
}

// funcID mints the same go:<pkg>.<recv>.<name> / go:<pkg>.<name> node ID
// GoParser.Parse mints for the same declaration, from a resolved
// *types.Func instead of source text. pkg is fn.Pkg().Name(), the package's
// source name (matching f.Name.Name in GoParser) — not its import path.
func funcID(fn *types.Func) graph.NodeID {
	if fn.Pkg() == nil {
		return ""
	}
	qual := fn.Pkg().Name() + "."
	if recv := recvTypeName(fn); recv != "" {
		qual += recv + "."
	}
	qual += fn.Name()
	return graph.NodeID(ids.Mint("go", qual))
}

// varID mints the same go:<pkg>.<name> node ID GoParser.Parse mints for a
// package-level ValueSpec var, from a resolved *types.Var instead of source
// text. pkg is v.Pkg().Name(), the package's source name (matching f.Name.Name
// in GoParser) — not its import path.
func varID(v *types.Var) graph.NodeID {
	if v.Pkg() == nil {
		return ""
	}
	return graph.NodeID(ids.Mint("go", v.Pkg().Name()+"."+v.Name()))
}

// recvTypeName returns the base receiver type name of a method's signature
// ("" for a plain function), unwrapping a pointer receiver. types.Named.Obj
// already excludes any generic instantiation's type arguments (mirrors
// recvName in goparser.go, "drop generics brackets", but working from a
// resolved type instead of an *ast.Expr).
func recvTypeName(fn *types.Func) string {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return ""
	}
	t := sig.Recv().Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if n, ok := t.(*types.Named); ok {
		return n.Obj().Name()
	}
	return ""
}

// goVersionGate reports whether the module at root declares a go directive
// newer than the toolchain this binary was built with (built, as returned by
// runtime.Version()). A missing or unreadable go.mod, a missing go line, or
// an unparseable version never skips: the pass then falls back to its
// per-package error reporting.
func goVersionGate(root, built string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", false
	}
	var mod string
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "go" {
			mod = f[1]
			break
		}
	}
	if mod == "" {
		return "", false
	}
	modV := "go" + mod
	builtV := built
	if i := strings.IndexAny(builtV, " +"); i >= 0 {
		builtV = builtV[:i]
	}
	if !version.IsValid(modV) || !version.IsValid(builtV) || version.Compare(modV, builtV) <= 0 {
		return "", false
	}
	need := version.Lang(modV)
	return fmt.Sprintf("typed-call pass skipped: module requires go%s but spectackle was built with %s; rebuild with go install github.com/jxsl13/spectackle@latest using Go >= %s or upgrade to a release built with it", strings.TrimPrefix(need, "go"), builtV, strings.TrimPrefix(need, "go")), true
}
