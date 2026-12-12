# Plan D implementation (medical card): patch series

Plan: `../2026-12-12-medical-card-finish-feeding-allowlist-plan.md`.

These seven patches are Tasks 1–7 of Plan D, implemented and replayed in a
scratch clone of `miranda-medical-card` (each task: tests red on the parent,
gate green on the commit: gofmt/goimports, golangci-lint, `go test -race`,
`go mod tidy -diff`). They are NOT applied to the real `miranda-medical-card`
repository yet, and Plan D itself has not been through the review swarm.

Base: `miranda-medical-card` `master` at `8905b20` ("ADR 013: record Miranda's
tool choice on production").

Apply on a branch of that repository:

```bash
cd <path to miranda-medical-card>
git switch -c finish-feeding-allowlist 8905b20
git am <path to this directory>/*.patch
```

Verified: applying them to a fresh clone at `8905b20` produces a tree
identical to the verified scratch branch.

Task 8 of the plan (deploy to the host, register the terminal's token) is a
manual owner/controller step and has no patch.

Open questions for the owner are listed at the end of the plan (default target
of `finish_feeding`, `endedAt == startedAt`, `/files` for restricted tokens,
an ADR 014, an `open` flag on `list_feedings`, a separate dependency bump for
the 17 reachable govulncheck findings on that repository's master).
