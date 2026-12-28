# taskhub

taskhub runs task hubs for coding agents inside the agterm terminal. The module path is `github.com/asphodel-labs/taskhub`.
See `docs/plans/` for the design.

## Commands

- `make build`: build `bin/taskhub` from `./cmd/taskhub`.
- `make test`: run `go test ./...`.
- `make lint`: check `gofmt -l .`, run `go vet ./...`, then run `golangci-lint run ./...` if it is installed.
- `make demo`: run `taskhub serve --demo`.
- `go test -race ./...`: run the tests with the race detector.

## Package layout

- `cmd/taskhub/`: parse `--hub`, choose the subcommand.
- `internal/config`: load and check `config.toml`, find the projects of a hub.
- `internal/execx`: the `Runner` interface for external commands.

## Rules

- `agtermctl`, `claude` and `git` go through `execx.Runner`. Tests give a fake runner and never call the real programs.
- `Runner.Run` returns an error only when the command cannot start or the context ends. A non-zero exit gives the exit code and a nil error.
- A command serves exactly one hub, from `--hub` or `TASKHUB_HUB`. Only `up --all`, `status` and `serve --demo` run without one.
- No personal path, name or company in tracked files.
- Every change needs new or updated tests. Run `make test` and `make lint` before a commit.
