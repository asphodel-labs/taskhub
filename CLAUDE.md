# taskhub

taskhub runs task hubs for coding agents inside the agterm terminal. The module path is `github.com/asphodel-labs/taskhub`.
See `docs/plans/` for the design.

## Commands

- `make build`: build `bin/taskhub` from `./cmd/taskhub`.
- `make test`: run `go test ./...`, then `node --test web/logic.test.mjs` if node is installed.
- `make lint`: check `gofmt -l .`, run `go vet ./...`, then run `golangci-lint run ./...` if it is installed.
- `make demo`: run `taskhub serve --demo`: the page with sample data in a temporary folder, without config, agterm or Claude.
- `go test -race ./...`: run the tests with the race detector.
- `TASKHUB_EVAL=1 go test -v -count=1 -timeout 60m ./internal/route/eval`: check the router's decisions with the real model. It costs money; the last score is in `docs/checks.md`.

## Package layout

- `cmd/taskhub/`: parse `--hub`, choose the subcommand. `up.go` has `up`, `down` and `status`. Its tests start real servers: the test program runs `serve` with a fake agterm, whose state is one file.
- `internal/config`: load and check `config.toml`, find the projects of a hub.
- `internal/store`: the SQLite database of one hub: schema, revision, tasks, runs, messages, deliveries. A change that must be all-or-nothing is one exported method with one write transaction.
- `internal/claudelog`: read the log that Claude Code writes for a conversation.
- `internal/engine`: the pass every 1.5 s: open sessions, read logs, paste the user's texts, end runs. Only the process that holds `engine.Lock` may use it.
- `internal/demo`: the sample data of `serve --demo`. It goes through the store like real work, and is then moved into the past.
- `web`: the page, plain HTML, CSS and JavaScript without a build step. `logic.js` has no DOM access and is tested with node; `app.js` draws and sends.
- `internal/execx`: the `Runner` interface for external commands.
- `internal/agterm`: one agterm window through `agtermctl`: tree, sessions, paste, screen, the rules for an empty input line.
- `internal/launch`: replace the process in a pane with Claude: flags, settings file, environment, first prompt. Tests replace `Launcher.Exec`.
- `internal/hook`: the hooks of a hub session. A failure goes to `hook.log` and exits 0; only `hook wait` exits 2, which wakes Claude.
- `internal/prompts`: the texts for the agents: `agent.md`, the facts that go with a prompt, and the texts of hooks.

## Rules

- `agtermctl`, `claude` and `git` go through `execx.Runner`. Tests give a fake runner and never call the real programs. The only exception is the routing check behind `TASKHUB_EVAL=1`.
- `Runner.Run` returns an error only when the command cannot start or the context ends. A non-zero exit gives the exit code and a nil error.
- A command serves exactly one hub, from `--hub` or `TASKHUB_HUB`. Only `up --all`, `status` and `serve --demo` run without one.
- Database tests use a real SQLite file in `t.TempDir()`, never `~/.local/share/taskhub`.
- No personal path, name or company in tracked files.
- Every change needs new or updated tests. Run `make test` and `make lint` before a commit.
