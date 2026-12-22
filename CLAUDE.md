# Newton

Newton is a local orchestrator, written in Go, that moves tickets forward using Claude Code agents. It runs on
Linux only, serves a single user and listens locally. For details, see `README.md` and
`docs/superpowers/specs/2026-12-20-newton-design.md`. Limits, audit, integration, measurements and the Docker
daemon reserved for agents are all described in `README.md`.

## Commands

- `make build`: build `bin/newton` and `bin/fakeclaude`.
- `make test`: run `go test ./...`.
- `make lint`: fail on files not formatted by `gofmt`, then run `go vet ./...`.
- `make check`: lint, tests, script tests and build.
- `make essai`: build, then start a test instance on `127.0.0.1:7778` with a fake CLI and temporary data.

CI runs the same steps as `make check`, but tests with `go test -race -short ./...`; `-short` skips long tests,
browser tests among them.

## Repository map

- `cmd/newton`: the executable.
- `cmd/fakeclaude`, `cmd/fakegh`: fake CLIs used by tests.
- `internal/engine`: launches the agents and moves tickets forward.
- `internal/workflow`: pure rules that decide a ticket's next state.
- `internal/store`: SQLite database.
- `internal/web`: pages, with embedded `templates/` and `static/` files.
- `internal/runner`: calls the Claude CLI and reads its output.
- `internal/agents/defs`: agent instructions, embedded in the executable.
- `docs/superpowers/`: design and plans.

## Language

- Everything new or modified is in English: identifiers, file names, comments (including `// Package …`) and
  documentation (`CLAUDE.md`, `README.md`, `docs/`).
- Existing content (`README.md`, `docs/`, comments, migration names) is in French. This is expected: translate
  only what your ticket modifies, never a whole file in passing.
- Stay in French: user interface text, error and log messages, commit and PR descriptions.
- This rule covers repository files only. It does not change the language an agent uses for its ticket sheet
  and answers (French, as its instructions say).

## Code

- Every package in `internal/` has a `// Package …` comment; each executable in `cmd/` has a comment describing
  the command.
- Code is formatted with `gofmt`.
- Add no dependency unless necessary. There are two direct ones: `goldmark` and `modernc.org/sqlite`.
- The interface is plain HTML, CSS and JS embedded in the executable: no Node, no build step.
