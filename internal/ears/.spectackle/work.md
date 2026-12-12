---
schema: v1
---

## T-01M9NV1EH6F7H8NSK2BXSV7KYV lint the whole rule paragraph so a wrapped response clause is judged as written
kind: task
state: draft
created: 2026-12-12
parent: P-01M9NTXZ4SFWZSYRAC3M4ZBMNJ
grilled: 2026-12-12 open=1
targets: go:ears.LintSentence, go:ears.LintFile

Goal
A rule sentence hard-wrapped across lines in spec.md is linted as one sentence; W001 no longer fires when the verifiable token is on a continuation line (issue 275).

Reproduction (verified on HEAD)
In a spec.md, write ## X-001 then WHEN Execute is called twice, the dispatcher SHALL make on one line and go:backend.TestX observe 2 Kernel lookups across 2 Execute calls. on the next. check reports W001 at the first line. Joined on one line, no warning.

Changes
- internal/ears/ears.go: find the function that walks spec.md headings and passes rule text to LintSentence (grep LintSentence callers in internal/ears and internal/spec). Join the rule paragraph (all non-blank lines after the heading up to the next blank line, heading, or rationale marker as the parser defines it) with single spaces before linting; report findings at the paragraph's first line. Make sure the spec parser (internal/spec cascade/parse) already joins paragraph lines into Rule.Text; if it keeps only the first line, fix that too so get/find show the full sentence, and add a test there.
- Do not change W001's regex.

Tests
- internal/ears: wrapped paragraph -> no W001; genuinely unverifiable wrapped paragraph (SHALL behave well split on two lines) -> still W001 (E004 may also fire; assert W001 present); E001 still fires when SHALL is absent across lines.
- internal/spec (if touched): wrapped rule round-trips its full text.

Scope boundaries
Only internal/ears and internal/spec parse code; do not touch internal/spec/author.go RetireRule/SetContextMode or internal/mcpserver.
Lease paths: internal/ears/ears.go#lint, internal/ears/ears_test.go, internal/spec/parse

Verification
go build ./... && go vet ./... && go test ./... (whole suite must stay green; report pre-existing flakes separately); make lint-specs

Protocol
Run as an implementer with SPECTACKLE_AGENT=<your implementer name>, driving the server headlessly (bin/spectackle call -root <root> NAME JSON; build with make build). 1) work op=start item=<this task> from the primary checkout; it returns a worktree root: edit, build and test ONLY there. 2) lease op=claim item=<this task> paths=<Lease paths below>; on conflict stop and report. 3) Implement, add the tests, run Verification until green. 4) Commit in the worktree with subject "spectackle <short task id>: <summary>". 5) work op=submit item=<this task>. 6) lease op=release. Never move items, never edit .spectackle files by hand, never touch files outside Scope. Report the final commit SHA, test output summary and anything left undone.
