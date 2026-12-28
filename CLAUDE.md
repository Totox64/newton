# Newton

Newton is a local orchestrator, written in Go, that moves tickets forward using Claude Code agents. It runs on
Linux only, serves a single user and listens locally. For details, see `README.md` and
`docs/superpowers/specs/2026-12-20-newton-design.md`. Limits, audit, integration, measurements and the Docker
daemon reserved for agents are all described in `README.md`.

## Commands

- `make build`: build `bin/newton` and `bin/fakeclaude`.
- `make test`: run `go test -timeout 0 ./...`.
- `make lint`: fail on files not formatted by `gofmt`, then run `go vet ./...`.
- `make check`: lint, tests, script tests and build.
- `make essai`: build, then start a test instance on `127.0.0.1:7778` with a fake CLI and temporary data.

CI runs the same steps as `make check`, but tests in three steps: `go test -timeout 0 -race -short ./...` (`-short`
skips long tests, browser tests among them), then two timing tests that skip themselves under `-race`:
`go test -timeout 0 -count=1 -run '^TestMesuresUnderOneSecond$' ./internal/web` and
`go test -timeout 0 -count=1 -v -run '^TestWeighLongHistoryUnderTwoCPUSeconds$' ./internal/engine`, whose step fails if
the test did not run and pass. `-timeout 0` removes Go's 10-minute limit per package, so a stuck test never stops on
its own.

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

## Tests

- A test database is opened with `storetest.Open` (`internal/store/storetest`), which copies an already migrated
  one. Only migration tests call `store.Open` on a new database. Inside `internal/store`, use `OpenSeededForTest`.
- A test in `internal/engine`, `internal/web` or `cmd/newton` starts with `t.Parallel()`, or has a
  `// Not parallel:` comment saying why.
- Tests never call the real `claude` or `gh` CLI: they use `cmd/fakeclaude` and `cmd/fakegh`.
- Tests that depend on the machine (systemd, cgroups, reserved Docker daemon, Chrome) skip themselves and say why.
- Browser tests are in `cmd/newton/*browser_test.go`. They need Node and Chrome.
- A test that starts Node or Chrome uses `browserCommand`, never `exec.CommandContext`: it leaves nothing behind.

## Database

- Every schema change is a new numbered migration, `internal/store/migrations/NNN_*.sql`, with a `//go:embed`
  variable in `internal/store/migrate.go`, appended **at the end** of the `migrations` list: the database
  version is the number of migrations applied.
- Never edit or rename a merged migration. This includes `internal/store/schema.sql`, the first one.

## Documentation

- `README.md` describes visible behavior (screens, limits, data, options). A ticket that changes behavior
  updates the matching section of `README.md`.

## Commits and pull requests

- Title: `type(scope): description`, scope optional. The description is in French, without a ticket number.
- Example: `feat(action): amélioration de l'ux d'une action`.

## Pitfalls

- Changing CI files (`.github/workflows/`) stops the ticket at a checkpoint.
- Modifying or deleting an existing test must be justified by the spec.
- Never try things on the running instance (`127.0.0.1:7777`) or the real data directory: use `make essai`.
- `internal/agents/defs/` holds the instructions of all agents, for all projects: touch them only if the ticket
  asks for it.
