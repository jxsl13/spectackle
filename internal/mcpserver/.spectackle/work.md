---
schema: v1
---

## B-01KYTK0BGRF7X9PEY3QKWQ7TQA a rule added outside any record lifecycle has no edge to commit it, which invites bypassing the branch and PR flow
kind: bug
state: draft
created: 2026-07-30
targets: internal/mcpserver/tools.go

OBSERVED on myself, which is the only reason it is worth filing: I added RECMERGE-004 with rule op=add while no record was active. The server wrote spec.md and made its own spectackle-paren-rule edge commit, and I then pushed that commit straight to main - bypassing the one-task one-branch one-PR flow this repository otherwise holds to. Nothing else rode along and main is clean, but the path was wrong and I reached for it because the alternative was unclear.

THE GAP. Every other write in this system is carried by a lifecycle edge: a move commits, pushes, opens or merges a PR, and the gates run. A standing rule is explicitly meant to be added the MOMENT a learning emerges - the workflow says so - which is frequently not while a record happens to be active. So the one write the process most wants to be immediate is the one write with no edge to carry it. The natural next step for an agent in that position is a manual git command, which is exactly the behavior the flow exists to prevent.

WHAT IS NOT THE FIX: telling agents to always have an active record first. That inverts the instruction to cast learnings immediately, and it would make a rule addition cost a full lifecycle - which is how learnings end up in agent-private notes instead, the failure the instruction is written against.

DIRECTION, and this needs a decision rather than a patch. Either a records-only write gets its own lightweight edge - commit, push, PR, gates - so the flow covers it, or rule op=add explicitly states that its write lands on the current branch and will be carried by the next edge, so the agent knows to leave it alone rather than improvise. The second is nearly free and may be sufficient; the first is more correct if rules should never sit uncommitted. Measure how long a pending rule typically waits for the next edge before choosing - if it is minutes, the cheap option wins.

VERIFY. Add a rule with no active record and confirm the surface tells the caller what happens to the write and what NOT to do about it. If the edge option is chosen instead, confirm the gates run on it and that a rule cannot reach main without them.

## T-01M0K3TT29EWST67ZG0TVGERYS surface and validate records-only context classifications
kind: task
state: done
created: 2026-08-21
parent: P-01M0K371V9EDV9Z3RTJEM4JBG7
refs: P-01M0K371V9EDV9Z3RTJEM4JBG7
rounds: 1
grilled: 2026-08-21 open=1
targets: docs/tools.md, internal/spec/author.go, internal/spec/author_test.go, internal/journal/journal.go, internal/replay/replay.go, internal/mcpserver/context.go, internal/mcpserver/context_test.go, internal/mcpserver/state.go, internal/mcpserver/tools.go, internal/mcpserver/tools_test.go

Scope
Compute context classification at the MCP boundary, expose it in state/check, and add a supported metadata mutation. Do not alter coverage-gate defaults or rule cascade semantics.

Files
- internal/mcpserver/context.go and internal/mcpserver/context_test.go
- internal/mcpserver/state.go and internal/mcpserver/state_test.go
- internal/mcpserver/tools.go and internal/mcpserver/tools_test.go
- the existing MCP registration file
- docs/tools.md when required by schema mirroring

Required APIs and behavior
1. Build one context status per workspace.ContextDirs entry from material presence, spec rules, and nonterminal items in that context. Class values are physical, historical-only, and records-only-live. The root context is always physical.
2. Add one #contexts state section with one compact cx record per non-root records-only context, including dir, class, declared mode, live-rule count, open-item count, and unresolved-binding count. Keep state read-only.
3. Add typed check errors context-records-only-live, context-logical-open-work, and context-logical-unbound-rule. Add warning context-logical-stale. Historical-only without logical mode passes.
4. Add context tool with op=set, dir, and mode. Mode accepts logical or empty or physical to clear. It rewrites only spec frontmatter through an atomic server-owned path, preserves all body bytes, validates the prospective classification before writing, and refuses logical mode with open work or unbound rules.
5. Register and document the schema consistently.
6. Tests cover physical, historical-only, undeclared live, valid logical, missing applies, stale applies, open work, stale declaration, read-only state, and mutation byte preservation. Existing coverage tests remain unchanged.

Verification
go test ./internal/mcpserver
go test ./...
go vet ./...

## T-01M9NV1E6KE3B80VDSNPMHW1H1 validate diff discovery covers linked-worktree branches and uncommitted work, and its freshness hash ignores lifecycle metadata; VAC proves constant integer ranges nonempty
kind: task
state: draft
created: 2026-12-12
parent: P-01M9NTXZ4SFWZSYRAC3M4ZBMNJ
grilled: 2026-12-12 open=0
targets: go:mcpserver.Server.itemDiff, go:mcpserver.validateHash, go:mcpserver.vacuousTestLines, go:mcpserver.hasLenGuard

Goal
A verdict stays fresh through its own journal commit and work op=submit; validate finds the implementation diff in an explicit linked-worktree root; ranging over a positive integer constant is not vacuous (issues 283, 281, 277).

Changes (all in internal/mcpserver/validate.go)
1. Normalized hash: validateHash (line ~175) hashes diffHash(diff). Introduce normalizeDiff(diff string) string that drops whole file sections whose path contains /.spectackle/ or starts with .spectackle/, drops lines starting with commit , index , and the [diff truncated] marker, and then, when the same file appears in several sections (several commits), keeps the sections in order (do not try to squash). Use the normalized text for diffHash inside validateHash and anywhere freshness is compared (grep diffHash and validateHash; latestValidateLine ~line 1040-1070). Keep the rendered diff unnormalized except that .spectackle sections are omitted from computed findings as well.
2. itemDiff (line ~57) fallbacks after merge and citing commits: (a) branch range: if HEAD's branch is not the primary branch, diff merge-base(HEAD, <primary>)..HEAD where primary is the main checkout's current branch (wt.CommonRoot gives the main root; git -C main rev-parse --abbrev-ref HEAD) or origin/HEAD; exclude records-only commits the same way citing() does (subjects starting spectackle(). (b) working tree: git diff HEAD (staged+unstaged) when non-empty. Source strings: branch <name> since merge-base <short>, working tree (uncommitted). Combine (a) and (b) when both exist. (c) When nothing is found, return source none (tried: merge of spectackle/<id>, commits citing <id>, branch range <range or n/a>, working tree) so the #diff block states what was attempted. Find where source none renders (grep d source in validate.go) and keep the absent line.
3. VAC (vacuousTestLines ~line 493 and the range check ~line 670): before flagging a range, if rng.X is a constant integer expression greater than zero, treat it as nonempty. Implement constIntPositive(expr ast.Expr, consts map[string]constant.Value) using go/constant over BasicLit INT, ParenExpr, UnaryExpr (+,-), BinaryExpr (+,-,*,/,<<) and identifiers bound by const declarations in the same file (collect from file decls and the enclosing function body). Only for range statements with no Key/Value restriction difference: Go 1.22 range over int. Zero, negative, variables, slices, maps, strings, channels, calls and iterators keep current analysis.

Tests (internal/mcpserver/validate_test.go)
- normalizeDiff: git show style (commit header, index lines, .spectackle/journal.ndjson section) and git diff style of the same change hash equal.
- End-to-end freshness: reuse the existing validate verdict tests' fixture; record verdict, commit a journal-only change, merge via the existing submit helper if present (grep work op=submit tests), validate state is not stale.
- itemDiff on a linked worktree (git worktree add) with a plain commit not citing the id -> source branch ...; with only unstaged edits -> working tree; nothing -> none (tried: ...).
- VAC table: range 100, range (2*50), const n = 3 then range n -> no finding; range 0, range -1, range k (var), range s (slice) -> finding unchanged.

Scope boundaries
Only internal/mcpserver/validate.go and validate_test.go. Do not touch the Env line another task adds to itemDiff's git closure (if you see cmd.Env = wt.CleanGitEnv(...), keep it).
Lease paths: internal/mcpserver/validate.go, internal/mcpserver/validate_test.go

Verification
go build ./... && go vet ./... && go test ./... (whole suite must stay green; report pre-existing flakes separately)

Protocol
Run as an implementer with SPECTACKLE_AGENT=<your implementer name>, driving the server headlessly (bin/spectackle call -root <root> NAME JSON; build with make build). 1) work op=start item=<this task> from the primary checkout; it returns a worktree root: edit, build and test ONLY there. 2) lease op=claim item=<this task> paths=<Lease paths below>; on conflict stop and report. 3) Implement, add the tests, run Verification until green. 4) Commit in the worktree with subject "spectackle <short task id>: <summary>". 5) work op=submit item=<this task>. 6) lease op=release. Never move items, never edit .spectackle files by hand, never touch files outside Scope. Report the final commit SHA, test output summary and anything left undone.

## T-01M9NV1F8AEZKV1VA336ET26ZJ decide op=ask accepts a multi-line question: first line is the title, the rest folds into context
kind: task
state: draft
created: 2026-12-12
parent: P-01M9NTXZ4SFWZSYRAC3M4ZBMNJ
grilled: 2026-12-12 open=0
targets: go:mcpserver.Server.decideAsk

Goal
A question carrying newlines mints one healthy submitted ADR instead of a refusal; nothing is ever written when validation fails (issue 223).

State on HEAD
decideAsk (internal/mcpserver/decide.go:58) already validates with item.CheckHeader before lifecycle.Draft, so no orphan is created; the refusal reads title must be a single line, naming a field the caller never sent.

Changes (internal/mcpserver/decide.go only)
- Normalize CRLF to LF, trim. Split the question at the first newline: title = first line trimmed; rest = remaining lines with blank lines removed (a blank line ends the item header, see item.CheckHeader) and each line trimmed of trailing spaces. If the title is empty after trimming (question starts with a newline), use the first non-empty line.
- Context = rest joined with newlines, then a newline, then in.Context if non-empty (keep the caller's context after the question detail). Validate with item.CheckHeader before Draft, as today.
- Every refusal message about the question names question, not title (map the CheckHeader error).
- Use the title (not the raw question) in the elicitation Message and enum description, the Emit text and the need decision line; elicitation Message may carry the full question.
- Update docs/tools.md decide section: multi-line questions accepted, first line becomes the title.

Tests (internal/mcpserver/decide_test.go or wherever decideAsk tests live; grep decideAsk in *_test.go)
- question with one newline -> ok need decision line, decide op=ls lists it, state submitted, title = first line, context contains line two.
- question with blank line between lines -> accepted, context has no blank line.
- question that is only whitespace/newlines -> refusal ! ARG E - ask requires question, nothing written (work.md unchanged).

Scope boundaries
Only internal/mcpserver/decide.go, its test file and docs/tools.md decide section.
Lease paths: internal/mcpserver/decide.go, internal/mcpserver/decide_test.go, docs/tools.md#decide

Verification
go build ./... && go vet ./... && go test ./... (whole suite must stay green; report pre-existing flakes separately)

Protocol
Run as an implementer with SPECTACKLE_AGENT=<your implementer name>, driving the server headlessly (bin/spectackle call -root <root> NAME JSON; build with make build). 1) work op=start item=<this task> from the primary checkout; it returns a worktree root: edit, build and test ONLY there. 2) lease op=claim item=<this task> paths=<Lease paths below>; on conflict stop and report. 3) Implement, add the tests, run Verification until green. 4) Commit in the worktree with subject "spectackle <short task id>: <summary>". 5) work op=submit item=<this task>. 6) lease op=release. Never move items, never edit .spectackle files by hand, never touch files outside Scope. Report the final commit SHA, test output summary and anything left undone.
