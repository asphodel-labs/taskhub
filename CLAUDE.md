# taskhub

taskhub runs task hubs for coding agents inside the agterm terminal. The module path is `github.com/asphodel-labs/taskhub`.
See `README.md` for the install and the config, `docs/usage.md` for the daily use, `docs/plans/` for the design, `docs/checks.md` for what was observed with the real agterm and Claude Code, and `docs/backlog/` for what is not built yet.

## Commands

- `make build`: build `bin/taskhub` from `./cmd/taskhub`.
- `make test`: run `go test ./...`, then `node --test web/logic.test.mjs` if node is installed.
- `make lint`: check `gofmt -l .`, run `go vet ./...`, then run `golangci-lint run ./...` if it is installed.
- `make demo`: run `taskhub serve --demo`: the page with sample data in a temporary folder, without config, agterm or Claude.
- `go test -race ./...`: run the tests with the race detector.
- `TASKHUB_EVAL=1 go test -v -count=1 -timeout 60m ./internal/route/eval`: check the router's decisions with the real model. It costs money; the last score is in `docs/checks.md`.

## Package layout

- `cmd/taskhub/`: parse `--hub`, choose the subcommand. `up.go` has `up`, `down` and `status`, `serve.go` the server and the demo, `review.go` the review from a link. The tests of `up` start real servers: the test program runs `serve` with a fake agterm, whose state is one file.
- `internal/config`: load and check `config.toml`, find the projects of a hub. `edit.go` changes single values in the text of the file for the settings on the page, and keeps the rest. A new key of a hub goes into `Settings` there and into `web/settings.js`.
- `internal/store`: the SQLite database of one hub: schema, revision, tasks, runs, messages, deliveries, documents to review. `schema.sql` is version 1; a later version adds a table in a file of its own (`pulls.sql`, `documents.sql`, `dialogs.sql`, `document_questions.sql`, `web_pages.sql`, `inbox.sql`, `branches.sql`, `label_colors.sql`, `open_pulls.sql`, `forms.sql`, `worktrees.sql`, `confirmations.sql`, `pull_notes.sql`, `reviews.sql`, `waits.sql`, `follows.sql`, `pull_queue.sql`, `review_closed.sql`, `snoozes.sql`, `pull_reviews.sql`, `code_reviews.sql`, `done_by_agent.sql`), an entry in `laterTables` and a higher `schemaVersion`, and `upgrade` adds what an older database lacks. A change that must be all-or-nothing is one exported method with one write transaction.
- `internal/claudelog`: read the log that Claude Code writes for a conversation.
- `internal/engine`: the pass every 1.5 s: open sessions, read logs, paste the user's texts, end runs. Only the process that holds `engine.Lock` may use it. `binding.go` keeps which window and root each hub uses, so that no other hub takes them.
- `internal/demo`: the sample data of `serve --demo`. It goes through the store like real work, and is then moved into the past.
- `tools/demovideo`: records the demo videos, and is not part of the released program. `record.mjs` plays the user in the real page with Playwright; the router and the agents follow the steps of `internal/demo/story.go`. In its folder: `npm install`, `npx playwright install chromium`, then `node record.mjs main`, `follow-up` or `review`. It needs ffmpeg and writes an MP4 and a GIF to `videos/`, which git ignores. The README shows the GIFs in `docs/demo/`: copy new ones there.
- `internal/server`: the HTTP API and the page of one hub, on 127.0.0.1. Agent text becomes HTML here; `document.go` does it for a document to review, with the line numbers for the notes, and for the lines that a question in it is about. `diffs.go` opens a pull request in the review of agterm and reads the notes there. `quiet.go` gives the last working day, which the page shows when nothing is open.
- `internal/git`: count the commits and changed lines on the main branch of a project, and find out whether a branch is merged and pushed, and read and remove worktrees.
- `internal/github`: read pull requests and the inbox with `gh`, find the repositories of the projects in their git remotes, and get the token of the hub's account. `activity.go` reads what others did in one, for the agent of its task.
- `internal/theme`: make the colors of the page from a theme file of the agterm app, with enough contrast.
- `internal/pullreview`: fetch the commits of a pull request, and read their files, lines and colors for the page.
- `internal/skills`: ask Claude Code which skills an agent has in a project.
- `internal/webrev`: read the document from the page of webrev, a skill that an agent can open in its session, and write notes as that page does. `engine/reviews.go` finds the pages.
- `internal/images`: save the images of a hub.
- `internal/e2e`: tests that run two hubs with the real `taskhub` program, a fake agterm and a fake Claude.
- `web`: the page, plain HTML, CSS and JavaScript without a build step. `logic.js` has no DOM access and is tested with node; `dom.js` makes and changes elements, `view.js` builds the parts of the page, `form.js` holds the form of a new task, `keys.js` has the only key listener of the page and decides who a key is for, `commands.js` lists the keys and the commands after `:` (without DOM access, also tested with node), `review.js` shows an open document, the questions in it and its notes, and draws the answers for the card in the task too, `settings.js` has the dialog with the settings of the hub, `changes.js` shows the changes of a pull request with its threads and the user's notes, `app.js` holds the state and sends. A new file goes into `embed.go` and into the list in `internal/server/server.go`.
- `internal/execx`: the `Runner` interface for external commands.
- `internal/agterm`: one agterm window through `agtermctl`: tree, sessions, paste, screen, the rules for an empty input line. `dialog.go` reads the dialog of a second agent, `review.go` the reviews of agterm.
- `internal/launch`: replace the process in a pane with Claude: flags, settings file, environment, first prompt. Tests replace `Launcher.Exec`.
- `internal/report`: the commands of a task's agent. `review_code.go` opens a review of a diff or a folder in agterm; `engine/code_reviews.go` reads it and answers the question.
- `internal/route`: the commands of the router. `eval` checks its decisions with the real model.
- `internal/hook`: the hooks of a hub session. A failure goes to `hook.log` and exits 0; only `hook wait` exits 2, which wakes Claude.
- `internal/prompts`: the texts for the agents: `agent.md`, `router.md`, the first text of a submitted form (`newtask.go`), the facts that go with a prompt, and the texts of hooks.

## Rules

- `agtermctl`, `claude`, `gh` and `git` go through `execx.Runner`. Tests give a fake runner and never call the real programs. Two exceptions: `internal/e2e` uses the real runner with fake programs in its `PATH`, and the routing check behind `TASKHUB_EVAL=1` calls the real Claude.
- `Runner.Run` returns an error only when the command cannot start or the context ends. A non-zero exit gives the exit code and a nil error.
- A command serves exactly one hub, from `--hub` or `TASKHUB_HUB`. Only `up --all`, `status` and `serve --demo` run without one.
- A new version of the database needs its own SQL file, an entry in `laterTables` and a higher `schemaVersion` in `internal/store/store.go`. Hooks of running agents upgrade it as soon as the program is replaced.
- Database tests use a real SQLite file in `t.TempDir()`, never `~/.local/share/taskhub`.
- No personal path, name or company in tracked files.
- Every change needs new or updated tests. Run `make test` and `make lint` before a commit.
