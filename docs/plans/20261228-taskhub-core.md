# taskhub core: task hubs inside agterm, separate for work and personal projects

## Overview

taskhub is a small local web app shown inside the agterm terminal. The user writes what should be done. The hub finds the project, opens a session with an agent, and shows the task's stage, steps, questions and result.

It reproduces the core of agterm-hub (article). Its code is not published, so this is a rebuild from the article text and screenshots.

Difference from the article: one binary runs several independent hubs (for example `work` and `personal`). Each hub has its own process, agterm window, projects root, database, router and port. No personal value is in the code: roots, windows, ports, models and agent commands come from a config file.

**In this plan:** task list, day journal, router, one companion session per task, agent reports, questions, permission requests, Done, Chat, autopilot, progress bar, recovery from failures.

**Second plan (not here):**
- webrev documents inside the hub, GitHub/GitLab inbox, "All quiet" statistics page, phone layout, `/` skill picker, right-click menus
- dialogs of the second agent shown in the hub. Until then the user opens the session to answer them
- files from a conversation opened in an overlay. Until then the hub shows images and web links only

## Context (from discovery)

- **Repository**: empty, branch `main`, no commits.
- **Sibling project**: `argus`, by the same author, is Go, with a `Makefile`, TOML config and an `execx.Runner` interface for external commands. taskhub follows the same layout. `argus` is a reference only, not a dependency.
- **Installed**: Go 1.27.3, agterm 0.49.1 in Live sessions mode (all 24 open sessions report `backedByZmx: true`), Claude Code 2.1.358, codex.
- **Dependencies**: `modernc.org/sqlite` v1.64.0 (no cgo), `github.com/pelletier/go-toml/v2` v2.4.3, `github.com/yuin/goldmark` v1.8.8. Everything else is the standard library.
- **Existing hook**: `~/.claude/settings.json` runs `mailbox-chat.py claude-hook`, which reads the agterm mailbox of every Claude pane. The hub does not use that mailbox, so the two do not compete.
- **Existing hook**: `~/.claude/hooks/agterm-ask.py` answers `AskUserQuestion` in an agterm dialog. Hub agents start without that tool and use `taskhub need`.

### Decisions made by the user

| Question | Decision |
|---|---|
| Scope | Core first, second plan for the rest |
| Tech | Go, one binary, embedded plain HTML/CSS/JS, no frontend build step |
| Separation | One process and one agterm window per hub |
| Delivery to agents | Claude hook waits on the hub's SQLite database, no agterm mailbox |
| Agents | Claude leads and reports; a second agent only if the config names one |
| Workspace | Main checkout; the agent makes a worktree if its own rules call for it |
| Tests | Code first, then tests in the same task |
| Name | `taskhub` |

## Development Approach

- **testing approach**: Regular (code first, then tests in the same task)
- complete each task fully before moving to the next
- make small, focused changes
- **CRITICAL: every task MUST include new/updated tests** for code changes in that task, for success and error cases
- **CRITICAL: all tests must pass before starting next task**
- **CRITICAL: update this plan file when scope changes during implementation**
- run `make test` and `make lint` after each change

## Testing Strategy

- **Unit tests**: required for every task.
- **No real external programs in tests**: `agtermctl`, `claude` and `git` go through `execx.Runner`; tests give a fake that records arguments and returns set output.
- **Database tests** use a real SQLite file in `t.TempDir()`, never a mock.
- **Server tests** use `httptest`.
- **Page logic** (sorting, filters, progress, countdown) lives in `web/logic.js` without DOM access and is tested with `node --test`.
- **Page look**: `make demo` starts a hub with sample data and no agterm. Check each UI task there against the article's screenshots.
- **Whole path**: Task 19 runs two hubs against a fake agterm and a fake Claude.

## Progress Tracking

- mark completed items with `[x]` immediately when done
- add newly discovered tasks with ➕ prefix
- document issues/blockers with ⚠️ prefix
- update plan if implementation deviates from original scope

## Solution Overview

```
 page (in agterm overlay) --HTTP--> server (one per hub) --agtermctl--> agterm window
                                        |                                   |
                                        v                                   v
                                  hub.db (SQLite) <--taskhub commands-- router session
                                                  <--taskhub commands-- task sessions
                                                  <--taskhub hooks-----
```

- **Server**: stores, delivers, opens and closes sessions, notices silence. It uses no model.
- **Router**: a Claude session under the hub page. It decides where the user's text goes. It does not plan or do the work.
- **Task session**: a companion of the project's session. Its agent reports with `taskhub` commands.
- Commands and hooks write straight to SQLite and never call the server, so any part can restart mid-work (same as the article).

### Where this differs from the article

| Article | taskhub | Reason |
|---|---|---|
| Message number in the agterm mailbox, text in SQLite | Hook waits on SQLite | User decision; the existing mailbox hook would compete |
| Permission dialogs read from the screen and answered by typing keys | `PermissionRequest` hook returns the decision | Documented Claude Code hook output; no screen parsing |
| End of a turn read from the Claude log | `Stop` hook input | It carries `last_assistant_message` and `background_tasks` |
| Letter lost from the mailbox is sent again | Text without proof of delivery is shown with Resend | Sending again by itself could run the same request twice |
| Direct agterm socket | `agtermctl` | Documented interface. If Task 13 measures more than 50 ms of CPU per pass, record a follow-up |

### How the hubs stay separate

1. A process or command serves exactly one hub, from `--hub` or `TASKHUB_HUB`. Without one, or when the two differ, it exits with an error. Only `up --all`, `status` and `serve --demo` run without a hub.
2. The database path is built from the hub name: `~/.local/share/taskhub/<hub>/hub.db`. It is not configurable, so two hubs cannot share a file.
3. The database stores its hub name, resolved root and agterm window id. The server refuses to start when the config no longer matches them. `up --rebind` accepts the new values, and only when no task is open.
4. Config loading fails if two hubs share a window name or port, or if one root equals or contains another after symlinks are resolved.
5. A project is accepted only if its resolved path is inside the hub's root. The path is resolved again before each launch.
6. Agent and router commands work only with a run id that is active in that hub's database, from the pane of that run. Agents cannot use `up`, `down` or the internal commands.
7. Every page request carries the hub name, and the server refuses another hub's name with 421. A page left open after ports were swapped cannot show or post anything.
8. Notes about other running tasks list only tasks of the same hub.
9. The router can read only the hub's root (`blockReadsOutsideWorkingDirectories`; Task 2 checks this for `Read` and for shell commands such as `cat`).

**Limit, to state in the README:** this separates the hubs' data and flow. It is not a sandbox. Task agents run as the user, with the user's Claude settings. They can read any file the user can, including the other hub's database, and can call the other hub's local port.

## Technical Details

### Layout

```
cmd/taskhub/main.go      parse --hub, choose the subcommand
internal/config          load and check config.toml, find projects
internal/execx           Runner for external commands
internal/store           schema, transactions, queries
internal/agterm          windows, tree, sessions, overlay through agtermctl
internal/launch          start Claude in a pane: flags, settings file, first message
internal/hook            Claude hook handlers
internal/report          commands of task agents
internal/route           commands of the router
internal/engine          the pass every 1.5 s
internal/server          HTTP API, embeds web/
internal/prompts         agent.md, router.md (embedded)
web/                     index.html, style.css, app.js, logic.js
```

### Config: `~/.config/taskhub/config.toml`

```toml
[hubs.work]
title = "Work"
root = "~/sources/work"
window = "work"            # agterm window name, created if missing
port = 7801
scan_depth = 1             # look for git repos this deep under root
exclude = ["old-repo"]

[hubs.work.router]
command = ["claude", "--model", "opus", "--effort", "low"]

[hubs.work.agent]
command = ["claude"]
# second = ["codex", "--no-daemon"]   # optional right pane

[hubs.work.env]            # extra environment for this hub's sessions
# GH_CONFIG_DIR = "~/.config/gh-work"

[[hubs.work.projects]]     # optional, only to override what the scan finds
path = "backend"
workspace = "services"     # agterm workspace, default "projects"
description = "API and jobs"

[hubs.personal]
title = "Personal"
root = "~/sources/personal"
window = "personal"
port = 7802
```

Defaults: `scan_depth = 1`, the router and agent commands above, no second agent. Unknown keys are an error.

### Database

Opened with `_journal_mode=WAL&_busy_timeout=5000&_txlock=immediate&_pragma=foreign_keys(1)`. Times are Unix milliseconds; agterm's `lastSelectedAt` is in seconds and is converted when read.

| Table | Main columns |
|---|---|
| `meta` | `key`, `value`: hub name, root, window id, schema version, hub-wide autopilot, `revision` |
| `tasks` | `id`, `title`, `project_path`, `state`, `stage`, `phrase`, `steps` (JSON), `steps_done`, `left_min`, `left_at`, `autopilot`, `result`, `result_kind`, `unread`, `draft`, `created_at`, `finished_at` |
| `runs` | `id` (random), `task_id` (null for the router), `state` (`starting`, `active`, `ended`), `session_id`, `pane_id`, `pid`, `conversation_id`, `turn` (`busy`/`idle`), `turn_no`, `turn_ended_at`, `last_words`, `background`, `waiter_pid`, `log_path`, `log_offset`, `started_at` |
| `messages` | `id`, `task_id`, `recipient` (`task`, `router`, `user`), `author` (`user`, `agent`, `router`, `autopilot`, `system`), `kind` (`text`, `stage`, `step`, `question`, `answer`, `result`, `note`), `body`, `source_id` (the user message it came from), `question_id`, `run_id`, `state`, `reason`, `created_at` |
| `questions` | `id`, `task_id`, `run_id`, `source` (`need`, `permission`, `silence`, `router`), `text`, `options` (JSON), `recommended`, `state` (`open`, `answered`, `closed`), `answer`, `answered_by`, `auto_at`, `held`, `hook_pid` |
| `offers` | `id`, `task_id`, `run_id`, `message_id`, `text`, `state` (`open`, `sent`, `dismissed`, `expired`) |
| `attachments` | `id`, `message_id`, `position`, `name`, `mime`, `path` (inside the hub's data folder) |
| `estimates` | `task_id`, `given_min`, `given_at`: what the agent reported, before correction |

- **Task states**: `new` → `opening` → `running` → `done`. Side states: `lost` (session gone before a result), `moved` (another session took the work). `done`, `lost` and `moved` can go back to `new` through a follow-up or Start again, with the same number and conversation.
- **Message states**: `shown`, `queued`, `claimed`, `delivered`, `uncertain`, `unsent`.
- **"Needs you"** is not stored. It means the task has an open question, an open offer, or an unread `--answer` result.
- **Runs**: each start of Claude is a run with its own id, passed as `TASKHUB_RUN`. Every hook and command checks that its run is active, and that pane and conversation match. Late events of an older run are ignored. `/clear` ends the run; compaction does not.
- **Revision**: triggers on every table raise `meta.revision` in the same transaction as the change. State is read together with its revision, which is the `ETag`.

### Delivery of a message

1. The server stores the text as `queued`, with the question id if it answers one.
2. `taskhub hook wait` runs with `asyncRewake` and `timeout: 2000000` (the value the agterm recipe uses) from `SessionStart`, `UserPromptSubmit`, `PostToolUse` and `Stop`. It exits at once if this run already has a live waiter. Otherwise it checks the database every 300 ms.
3. **Idle agent**: only `hook wait` delivers. Claude Code labels such a text "NOT USER INPUT", and without an explanation the model ignores it, so `agent.md` and `router.md` say that hook text ending with the mark is the user's own message (tested wording in `docs/checks.md`). In one write transaction it checks the run, marks all queued messages `claimed` in order, and marks the turn `busy`. It prints them to stderr and exits with code 2, which starts a new turn.
4. **Busy agent**: only `hook tool` (`PostToolUse`, synchronous) delivers, as `additionalContext`. It skips calls that carry `agent_id`, so a subagent never takes the user's text. It claims only what fits in 10,000 characters, in order: Claude Code cuts longer `additionalContext`. The rest waits until the agent is idle.
5. Each delivered text ends with `[taskhub message N]`. When that mark appears in the Claude log, the message becomes `delivered`. Only two kinds of lines count: `type: user`, and an attachment of type `hook_additional_context`. The raw hook output is logged too and proves nothing.
6. No mark within 30 s, or the run ended first: the message becomes `uncertain`. The page shows "May not have been read" with Resend. The hub never sends it again by itself.
7. A queued message while the agent is idle and has no live waiter: the page shows "The agent is not listening", with Open session and Wake. Wake types a short fixed line into the pane, only on the user's click.

This promises that each message is claimed once and that no text disappears silently. It does not promise that the model reads a message exactly once.

The first message is not delivered by a hook. `taskhub launch` claims it and passes it as Claude's first prompt, so a leading `/skill` works. Steps 5 and 6 apply to it too.

### Answers

- An answer is one transaction: the question must be `open` and not replaced; it becomes `answered`, and exactly one answer message is created (unique on `question_id`). A second click, a hold and the autopilot all use the same check, so only the first wins.
- Delivery of an answer checks that its question is `answered` by this message, not that it is still open.
- A new `need` closes the task's older `need`. An answer that arrives for a closed question goes back to the input box with the new question.
- Permission questions belong to one hook process. Several can be open at once. The answer goes only through that process. The question closes when the process ends, or when a later event shows that the user answered in the terminal: `PostToolUse` or `PostToolUseFailure` with the same tool, input and agent, or `Stop`, `StopFailure` or `Interrupt`. Claude Code does not end the hook after a Yes in the terminal, so the hook exits by itself when its question is closed.

### Router messages

- Text for the router has recipient `router` and is delivered the same way as text for a task.
- Each router action is unique by user message, action, target and `--part`. A repeat returns the earlier result instead of acting again. After a router restart, an unfinished message is delivered again together with the list of actions already done for it.
- `ask` opens a request with its own number and the agent replies with `taskhub reply N 'text'`. The reply goes to the router, which then calls `answer`.
- `start`, `forward` and `offer` accept only messages written by the user. A part cut out of a longer message is shown with a link to the full text.
- An offer expires when the task gets a new question, a new run or a result.

### Launch

1. Resolve the project path again and check that it is inside the root.
2. Save a run in state `starting`, then `agtermctl session new --parent <project session> --cwd <project> --name <title #N> --no-select --json`, then save the session id.
3. `agtermctl session restart --target <id> --pane-id <pane> --command "'<path>/taskhub' --hub work launch task 12 <run id>"`.

After a crash between these steps, the engine looks for a companion with that name in the hub's window and uses it. It opens a new one only when the tree was read successfully and has none.

The command line holds only fixed words, the hub name, a number and the run id. The binary's path is the only quoted part; `up` refuses a path that contains a quote. `launch` records its pid, sets `TASKHUB_HUB`, `TASKHUB_RUN` and the hub's `env` (which may not set `TASKHUB_*` or `AGTERM_*`), then replaces itself with Claude (`syscall.Exec`), so the recorded pid is Claude's:

```
claude <config flags> --settings <data>/agent-settings.json \
  --append-system-prompt-file <data>/agent.md \
  --disallowedTools=AskUserQuestion --name '<title>' -- '<first message>'
```

`--disallowedTools=` needs the `=` form: the flag takes a list and would otherwise swallow the prompt.

### Commands

| Who | Command | Effect |
|---|---|---|
| user | `up [--all] [--rebind]`, `down`, `status` | Start, stop, show a hub |
| agent | `stage STAGE 'phrase' [--left MIN]` | `analyzing`, `planning`, `implementing`, `reviewing`, `finalizing`, `waiting` |
| agent | `plan DONE 'step' 'step' …` | Steps and how many are done |
| agent | `need 'question' 'answer' … [--image FILE]` | Open question; one answer may end with `(Recommended)` |
| agent | `finish 'result' --good\|--bad\|--answer` | Refused while steps are left; names them |
| agent | `moved 'who'` | Close the task without a result |
| agent | `reply N 'text'` | Answer a question from the router |
| agent, router | `history [TASK]` | The task's conversation |
| router | `tasks`, `projects`, `show TASK` | Read state |
| router | `start MSG PROJECT 'title' [--part 'text'] [--note 'text']` | New task from the user's message |
| router | `forward MSG TASK [--part 'text']` | Pass the user's words to a task |
| router | `offer MSG TASK [--part 'text']` | Put an approval under a task; the user sends it with one click |
| router | `answer MSG 'text'`, `say 'text'` | Write in Chat |
| router | `ask TASK 'question'` | Ask the task's agent |
| router | `settle TASK question\|result\|waiting\|working ['text']` | Say what a silent stop means |
| Claude | `hook wait\|start\|tool\|stop\|prompt\|permission\|interrupt` | Hook handlers |
| server | `serve`, `launch task N RUN`, `launch router RUN` | Internal |

- Agent commands take no task number. They find the task from `TASKHUB_RUN`, and check `AGTERM_PANE_ID` and `CLAUDE_CODE_SESSION_ID`.
- `--part` must be an exact piece of the user's message, otherwise the command fails. The router cannot add words in the user's name.
- `--note` is shown and delivered as the router's note, separate from the user's words.

### One pass (every 1.5 s)

```
if no task is open, no session waits to be closed and the router is alive: stop here
tree = agterm.tree()          (failed read -> change nothing in this pass)
open sessions for new tasks (at most 3 attempts, then show the reason)
for each active run:
  pid dead or session gone, no result        -> lost
  read new assistant text and delivery marks from the Claude log
  claimed message without a mark for 30 s     -> uncertain
  queued message, idle, no live waiter        -> "not listening"
  permission question whose hook process ended -> close it
  autopilot: set auto_at, answer when it is reached
  turn ended, no report, no background work    -> ask the router to settle
  turn ended, no report, background work 10 min -> ask the router to settle
  router silent for 60 s                       -> show the last words as a question
close sessions of finished tasks
relaunch the router if its pid is dead
set the hub's status in the sidebar
```

- **Automatic close** needs all of: `finish` was called, the turn ended, no background work, no queued message or open question, the session was never selected since its launch (`lastSelectedAt` is missing and `active` is false; agterm leaves the field out until the first selection), and the second pane (if any) is idle. The last two are read again right before closing. If the session is not in the tree, or anything else is unclear, it stays open with a Close button. Closing uses `--undoable`.
- **Stop** sends Esc to the main agent only. The second agent keeps running, and the page says so.
- **Silence is never success**: only `finish`, or a `settle … result` by the router, ends a task.

### Progress bar

- Share done = time worked ÷ (time worked + corrected minutes left). Time worked counts from the start of the task and leaves out the time spent waiting for the user.
- The page moves the bar every second between reports, up to 95%. It never moves back unless the agent reports more minutes than before.
- Correction: the median of real ÷ estimated time over this hub's last 30 finished tasks, once there are 5.
- Without `--left`, the bar shows finished steps.

### HTTP API (127.0.0.1 only)

| Route | Purpose |
|---|---|
| `GET /api/state` | Tasks, counts, journal, chat. `ETag` is the database revision; `304` when unchanged |
| `GET /api/tasks/{id}` | One task's conversation, also with `ETag` |
| `POST /api/send` | Text to the router, or to a task if `task` is set |
| `POST /api/questions/{id}/answer`, `…/hold` | Answer; take over from autopilot |
| `POST /api/offers/{id}/send`, `…/dismiss` | Approvals waiting for a click |
| `POST /api/tasks/{id}/{action}` | `stop`, `restart`, `close`, `open`, `wake`, `autopilot`, `draft`, `read` |
| `POST /api/messages/{id}/resend` | Send an `uncertain` or `unsent` message again |
| `POST /api/autopilot` | Hub-wide autopilot |
| `POST /api/attachments`, `GET /attachments/{id}` | Images only |

Any web page in the user's browser can send requests to a local port, and here a request can start an agent. So the server checks that `Host` is `127.0.0.1:<port>`, and rejects cross-origin writes with `http.CrossOriginProtection`. Every `/api` request must also carry `X-Taskhub-Hub` with this hub's name. Agent text becomes HTML on the server through goldmark with raw HTML off, and a `Content-Security-Policy` allows only the hub's own scripts.

## What Goes Where

- **Implementation Steps**: everything inside this repository.
- **Post-Completion**: personal config, hotkey and hook lines in `~/.config/agterm`, a real day of use.

## Implementation Steps

### Task 1: Set up the Go project

**Files:**
- Create: `go.mod`, `Makefile`, `.gitignore`, `.golangci.yml`, `CLAUDE.md`
- Create: `cmd/taskhub/main.go`, `cmd/taskhub/main_test.go`
- Create: `internal/execx/execx.go`, `internal/execx/execx_test.go`

- [x] create module `github.com/asphodel-labs/taskhub` (same organisation as `argus`) and `make build`, `make test`, `make lint`, `make demo` targets
- [x] add subcommand dispatch with a global `--hub` flag and `TASKHUB_HUB`; an unknown command, a missing hub, or `--hub` that differs from `TASKHUB_HUB` exits 2 with a clear message; `up --all`, `status` and `serve --demo` need no hub
- [x] add `execx.Runner`: `Run(ctx, stdin, name, args…)` returns stdout, stderr, exit code; an error only when the command cannot start or the context ends
- [x] write tests for dispatch (known, unknown, missing hub, conflicting hub, commands without a hub) and for `Runner` (zero exit, non-zero exit, missing program, timeout)
- [x] run `make test` and `make lint` - must pass before task 2

### Task 2: Check the outside behaviour the design depends on

**Files:**
- Create: `docs/checks.md`
- Create: `internal/hook/testdata/*.json`, `internal/agterm/testdata/*.json`

Run each check in a throwaway agterm window and a temporary git repo. Record the command, the output and the version in `docs/checks.md`. Remove personal values from saved files.

**agterm**
- [x] `session new --parent … --no-select`, then `session restart --command`, starts Claude in a session that was never shown, also in a window that is not in front
- [x] the exact launch line works from fish with a space in the binary's path; the pid recorded by `launch` is Claude's
- [x] when `lastSelectedAt` changes, and whether it is missing for a session that was never selected ⚠️ it is missing, so "missing" cannot keep a session open: Automatic close and Task 14 changed
- [x] in a `--chromeless --js` overlay: a `target=_blank` link opens in the browser, and the `--agterm-*` colours are present

**Delivery**
- [x] an `asyncRewake` hook given through `--settings` wakes an idle Claude with the stderr text; the hooks from the user's settings, `mailbox-chat.py` included, still run ⚠️ the wake works, but the model ignores the text unless the system prompt explains it: Delivery, Tasks 7 and 12 changed
- [x] the mark `[taskhub message N]` appears in the Claude log for all three ways: first prompt, wake, `additionalContext`. If not, choose another proof of delivery before Task 5 ⚠️ it does, but over 10,000 characters `additionalContext` is cut while the mark stays in the raw hook output: Delivery, Tasks 8 and 13 changed
- [x] whether a waiter survives: Esc right after a wake, Esc during a tool call, a failed turn, compaction, `/clear`, and its own timeout (test with a 5 s timeout) (it survives all but the timeout; a failed turn runs `StopFailure`: Tasks 7 and 9 changed)
- [x] two messages queued at once, and a turn that uses no tools: both texts arrive, in order
- [x] which hooks run for a turn started by a wake, and for the first prompt given on the command line; note whether `UserPromptSubmit` repeats that first prompt ⚠️ it does, and it also runs for a wake and for a subagent's report: Task 9 changed

**Permissions and router**
- [x] a `PermissionRequest` hook that waits 60 s and then answers `allow`, `deny` and `allow` with `updatedPermissions`: note whether the terminal dialog is visible meanwhile, and what happens to the hook when the user answers there first ⚠️ after Yes in the terminal the hook keeps running: Answers and Task 9 changed
- [x] the same for `ExitPlanMode` with `updatedInput`, for a subagent, and for two requests at once
- [x] where a "don't ask again" answer is saved for each suggested `destination`; a grant in the user's settings would affect both hubs (`session` and `localSettings` run; the other two from the documentation only)
- [x] `CLAUDE_CODE_SESSION_ID`, `TASKHUB_HUB` and `TASKHUB_RUN` are set in an agent's Bash command; the session id equals the hook's `session_id`, before and after `/clear`
- [x] the router flags work together and without a first prompt: `--permission-mode dontAsk`, an empty `--setting-sources`, `blockReadsOutsideWorkingDirectories` in `--settings`
- [x] with those flags a file outside the root is refused through `Read`, `Grep`, `cat`, `git -C` and a symlink; if any gets through, give the router no general shell and add `taskhub` commands for files and git history (all refused; ⚠️ `git` is refused inside the root too, and a wildcard rule for it can write files: Task 12 changed)

**Fixtures**
- [x] save real hook inputs, Claude log lines and `tree --json` output as test fixtures; add a test that every fixture is valid JSON with the fields this plan names
- [x] for each check that fails, mark it ⚠️ here and change the affected task before going on

### Task 3: Load the config and find projects

**Files:**
- Create: `internal/config/config.go`, `internal/config/projects.go`
- Create: `internal/config/config_test.go`, `internal/config/projects_test.go`
- Create: `config.example.toml`

- [ ] parse the TOML with unknown keys refused; expand `~`; fill defaults; refuse `TASKHUB_*` and `AGTERM_*` in `env`
- [ ] check hub names (`[a-z0-9-]+`), and refuse shared windows, shared ports, and roots that are equal or nested after symlinks are resolved
- [ ] scan the root for git repositories to `scan_depth`, apply `exclude` and project overrides, refuse paths that resolve outside the root
- [ ] write tests for a valid two-hub config, defaults, and that `config.example.toml` loads
- [ ] write tests for each refusal, including nesting through a symlink and an override with `../`
- [ ] run tests - must pass before task 4

### Task 4: Create the database

**Files:**
- Create: `internal/store/store.go`, `internal/store/schema.sql`, `internal/store/store_test.go`

- [ ] open `~/.local/share/taskhub/<hub>/hub.db` with folder mode 0700, apply the schema, store the hub name and schema version
- [ ] refuse a database whose hub name, root or window id differs from the config, or whose schema version is newer than the binary; add the rebind function, refused while a task is open
- [ ] add the `revision` triggers on every table, and a read function that returns data and revision from one transaction
- [ ] write tests for creation, reopening, and that the revision rises after a write from another process and never repeats after a restart
- [ ] write tests for wrong hub, changed root, changed window, newer version, and rebind with and without open tasks
- [ ] run tests - must pass before task 5

### Task 5: Store tasks, runs and messages

**Files:**
- Create: `internal/store/tasks.go`, `internal/store/runs.go`, `internal/store/messages.go`
- Create: `internal/store/tasks_test.go`, `internal/store/runs_test.go`, `internal/store/messages_test.go`

- [ ] add task creation and state changes, including the ways back to `new`; refuse changes that the state list does not allow
- [ ] add runs for tasks and the router: start, bind, end, turn changes; ignore events of a run that is not active
- [ ] add claiming for an idle and for a busy run, confirming by mark, and the change to `uncertain`, each in one write transaction
- [ ] add attachments with their message and order, drafts and estimates
- [ ] write tests for normal paths of each function
- [ ] write tests for refusals: ended run, late `SessionStart` or `Stop` of an older run, wrong pane, wrong conversation, and two connections claiming at once (exactly one gets the messages)
- [ ] run tests with `-race` - must pass before task 6

### Task 6: Control agterm

**Files:**
- Create: `internal/agterm/agterm.go`, `internal/agterm/tree.go`, `internal/agterm/agterm_test.go`

- [ ] parse `tree --json` into windows, workspaces, sessions and panes: `parent`, `paneID`, `active`, `lastSelectedAt`, `status`
- [ ] find a window by exact name; create it if missing, open it if closed; two windows with the same name are an error
- [ ] add: open session, open companion, split, restart pane with a command, send Esc, type the fixed wake line, select, close, status, open the hub page as an overlay
- [ ] every call names its target and window explicitly, so nothing falls back to "the active one"
- [ ] write tests for parsing the fixtures and for the exact arguments of each call
- [ ] write tests for errors: agterm not running, session missing, duplicate window name
- [ ] run tests - must pass before task 7

### Task 7: Start Claude in a pane

**Files:**
- Create: `internal/launch/launch.go`, `internal/launch/settings.go`, `internal/launch/launch_test.go`
- Create: `internal/prompts/prompts.go`, `internal/prompts/agent.md`

- [ ] write `agent-settings.json` with the hooks (`StopFailure` calls `hook stop`, `PostToolUseFailure` calls `hook tool`, which only closes a permission question there), each calling this binary by full path with `--hub`
- [ ] write `agent.md`: when to use each report command, that `need` ends the turn, that hook text with the mark `[taskhub message N]` is the user's own message, that a plan goes through `need` and not plan mode (plugin hooks on `ExitPlanMode` can block the session where the hub does not see it), that steps are written for the user, and that push, merge and publishing still need approval
- [ ] implement `launch task N RUN`: check run and pane, record pid and pane, claim the first message, set the environment, exec Claude; if exec fails, mark the message `unsent` with the reason
- [ ] build the first message: the user's words first, then image paths, then the router's note, then the list of other running tasks in this hub, then for a continued task the instruction to run `taskhub history`
- [ ] write tests for the argument list, settings content, environment and first message (new, continued, with a leading `/skill`)
- [ ] write tests for a wrong pane, an ended run, a missing `claude` and a task that is already running
- [ ] run tests - must pass before task 8

### Task 8: Deliver messages through hooks

**Files:**
- Create: `internal/hook/hook.go`, `internal/hook/wait.go`, `internal/hook/tool.go`, `internal/hook/wait_test.go`, `internal/hook/tool_test.go`

- [ ] implement `hook start`: bind conversation id and log path to the run; on `/clear` end the run, mark queued messages `unsent` and the task `lost`; on compaction change nothing
- [ ] implement `hook wait` and `hook tool` as described in "Delivery of a message", for task runs and the router run, with the size limit for a busy agent
- [ ] `hook wait` exits 0 when its run ended, Claude's pid is gone, or its parent closed the output pipe
- [ ] on an internal error a hook writes to `<data>/hook.log` and exits 0, so it never breaks the agent's turn
- [ ] write tests for delivery when idle and when busy, order of several messages, a text over the size limit while busy, and that a second waiter exits
- [ ] write tests that kill the hook before the claim, between claim and output, and after output: the text ends as `queued`, `uncertain` or `delivered`, never missing
- [ ] write tests for: subagent call, dead pid, changed conversation, ended run
- [ ] run tests - must pass before task 9

### Task 9: Track turns, questions and permission requests

**Files:**
- Create: `internal/store/questions.go`, `internal/store/questions_test.go`
- Create: `internal/hook/turn.go`, `internal/hook/permission.go`, `internal/hook/turn_test.go`, `internal/hook/permission_test.go`

- [ ] add questions and answers as described in "Answers", and offers with their expiry
- [ ] implement `hook prompt`, `hook stop` (also for `StopFailure`) and `hook interrupt`: turn state, last words, background work; a prompt typed in the terminal is saved as the user's message, but the launch prompt is not saved twice, and prompts that start with `<task-notification>` (a wake) or `<agent-message` (a subagent's report) are not saved
- [ ] implement `hook permission`: open a question with the tool, its input, and the options Yes, one per permission suggestion, and No; wait for the answer; return the decision JSON; close the question on the later events named in "Answers"
- [ ] for `ExitPlanMode`, show the plan text and return `updatedInput`, which the docs require for that tool
- [ ] never set `recommended` on a permission question, so autopilot cannot answer it
- [ ] write tests for each decision's JSON and for turn changes from the saved hook inputs
- [ ] write tests for: hook ended while waiting, Yes in the terminal while the hook keeps running, two requests at once, a request from a subagent, an answer in the terminal at the same moment as a click
- [ ] write tests for: double click, autopilot against a click, a new `need` before the old answer was picked up
- [ ] run tests - must pass before task 10

### Task 10: Add the agent's report commands

**Files:**
- Create: `internal/report/report.go`, `internal/report/report_test.go`
- Modify: `cmd/taskhub/main.go`

- [ ] find the task from the run, check pane and conversation; refuse with a clear message when this hub has no such active run
- [ ] implement `stage`, `plan`, `need`, `finish`, `moved`, `reply` and `history`; `finish --answer` marks the task unread
- [ ] `finish` is refused while steps are left and names them; `need` accepts at most one `(Recommended)`; `--image` copies a png, jpg, gif or webp into the hub's data folder
- [ ] store each `--left` value unchanged in `estimates`, and compute the correction from "Progress bar"
- [ ] write tests for each command's effect on the database
- [ ] write tests for errors: another hub's run, an ended run, unknown stage, steps left, two recommendations, a file that is not an image
- [ ] run tests - must pass before task 11

### Task 11: Add the router's commands

**Files:**
- Create: `internal/route/route.go`, `internal/route/route_test.go`
- Modify: `cmd/taskhub/main.go`

- [ ] accept these commands only from the active router run
- [ ] implement `tasks`, `projects`, `show`, `start`, `forward`, `offer`, `answer`, `say`, `ask`, `settle`
- [ ] check `--part` against the user's message; allow several `start` and `forward` calls for one message; `forward` to a finished task reopens it; images follow the message
- [ ] make actions repeatable as described in "Router messages"
- [ ] write tests for each command, including one message split into three parts, and a crash after the first part followed by a full repeat
- [ ] write tests for errors: call from a task pane, `--part` not in the message, a source message not written by the user, unknown project, an expired offer, `settle` on a task that has reported meanwhile
- [ ] run tests - must pass before task 12

### Task 12: Run the router

**Files:**
- Create: `internal/prompts/router.md`, `internal/launch/router.go`, `internal/launch/router_test.go`
- Create: `internal/route/eval/cases.json`, `internal/route/eval/eval_test.go`

- [ ] write `router.md`: the article's decision table; no planning, no added wishes; an approval such as "yes" or "push it" always goes through `offer`; hook text with the mark `[taskhub message N]` is the user's own message
- [ ] implement `launch router RUN`: working folder is the hub's root, tools `Bash`, `Read`, `Grep`, `Glob`, user settings not loaded, `editorMode` set to `normal`, reads outside the root blocked. The only allow rule is for the `taskhub` router commands; Claude Code itself allows `cat`, `ls` and `find` inside the root. No rule for `git`: `git log --output` writes files, so the router cannot read git history
- [ ] write tests for the argument list and settings, and that the only write commands allowed are the router's own
- [ ] add 15 routing cases (new work, follow-up, several requests, question, approval, a negated approval such as "don't push yet", unclear project). The runner creates a temporary hub with sample projects and a router run, and needs no engine
- [ ] keep the runner behind `TASKHUB_EVAL=1`: it calls the real model, the only exception to "No real external programs in tests"
- [ ] run the cases once and record the score and date in `docs/checks.md`; every approval case must end in `offer`
- [ ] run tests - must pass before task 13

### Task 13: Open and follow task sessions

**Files:**
- Create: `internal/engine/engine.go`, `internal/engine/open.go`, `internal/engine/follow.go`, `internal/engine/engine_test.go`

- [ ] hold a file lock per hub, so a second server for the same hub exits with a message
- [ ] find the project's session by path in the hub's window, or create it in its workspace; open the companion, the optional second pane, and launch the agent
- [ ] save each step as described in "Launch" and reuse a companion that already exists; ignore remote sessions, and never use a companion as a project's session
- [ ] if no `SessionStart` arrives within 60 s, also from the router, show "Session has not started, open it" (for example Claude's folder trust question)
- [ ] mark a task `lost` when its session or pid is gone before a result, but not when the tree could not be read
- [ ] read new assistant text and delivery marks from the log by offset, skipping subagents and lines it does not know; accept a mark only from the lines named in "Delivery of a message"
- [ ] move messages to `uncertain` and report "not listening" under the rules in "Delivery of a message"
- [ ] send running tasks a note when another task of this hub starts
- [ ] write tests for: new project session, existing session, second pane, a crash after each launch step, session gone, unreadable tree, no start, broken log line, message without a mark, no live waiter
- [ ] measure CPU time per pass with 10 open tasks; record the method and result in `docs/checks.md`
- [ ] run tests - must pass before task 14

### Task 14: Handle silence, autopilot and closing

**Files:**
- Create: `internal/engine/settle.go`, `internal/engine/autopilot.go`, `internal/engine/close.go`
- Create: `internal/engine/settle_test.go`, `internal/engine/autopilot_test.go`, `internal/engine/close_test.go`

- [ ] send silent stops to the router; after 60 s without a decision show the last words as a question
- [ ] autopilot, per task and hub-wide: set a 10 s deadline on questions with a recommended answer, answer as `autopilot` unless held
- [ ] close finished sessions under the rules in "One pass"; relaunch a dead router, at most 3 times in 10 minutes, then show the error in Chat
- [ ] set the hub session's status: blocked when a task needs the user, active when tasks run, otherwise idle
- [ ] keep closing sessions and restarting the router after the last task is done
- [ ] write tests with a fake clock for each deadline, a hold just before the deadline, and a server restart during the countdown
- [ ] write tests that autopilot never answers a permission or silence question or sends an offer, and that a session is closed when it has no `lastSelectedAt` and is not active, and is not closed when it was visited, is selected now, is missing in the tree, the second agent is busy, or a message is queued
- [ ] run tests - must pass before task 15

### Task 15: Serve the HTTP API

**Files:**
- Create: `internal/server/server.go`, `internal/server/state.go`, `internal/server/actions.go`, `internal/server/markdown.go`, `internal/server/server_test.go`
- Create: `web/embed.go`, `web/index.html` (empty page, filled in Task 16)
- Modify: `cmd/taskhub/main.go`

- [ ] add `serve`; listen on `127.0.0.1` only; check `Host` and `X-Taskhub-Hub`; reject cross-origin writes; set the `Content-Security-Policy`
- [ ] implement the routes in "HTTP API" with `ETag`; an answer to an outdated question returns 409 with the current one and keeps the draft
- [ ] turn agent text into HTML with goldmark, raw HTML off
- [ ] accept only png, jpg, gif and webp by content, up to 20 MB; serve files only by attachment id
- [ ] write tests for each route and for `304`
- [ ] write tests for: wrong `Host`, missing or other hub name on a read and a write, an `ETag` from before a restart, cross-origin write, script in agent text, oversized file, SVG upload, unknown id
- [ ] run tests - must pass before task 16

### Task 16: Build the task list and journal

**Files:**
- Create: `web/style.css`, `web/app.js`, `web/logic.js`, `web/logic.test.mjs`
- Modify: `web/index.html`, `cmd/taskhub/main.go`
- Create: `internal/demo/demo.go`, `internal/demo/demo_test.go`

- [ ] show the header with the hub's title, "N need you", search, autopilot and the tabs Tasks, Done, Chat; use agterm's theme colours with fallbacks for a browser
- [ ] show tasks grouped by project with stage, step, time, progress bar and autopilot mark; tasks that need the user are orange; add the filter buttons
- [ ] show the day journal and the "New task" box with image paste; poll once a second and redraw only on change, without losing focus or typed text; times, countdown and progress bar move between changes
- [ ] when the server answers with another hub's name, clear the page and ask to reopen it
- [ ] add `serve --demo`: sample data in a temporary database, no agterm
- [ ] write tests for grouping, filters, search, progress and durations, and that the demo data loads
- [ ] compare `make demo` with the article's first screenshot in light and dark themes
- [ ] run tests - must pass before task 17

### Task 17: Build the task view, Done and Chat

**Files:**
- Modify: `web/index.html`, `web/style.css`, `web/app.js`, `web/logic.js`, `web/logic.test.mjs`

- [ ] show the conversation: user's words in blue, finished steps, stages, images, notes, answers marked when autopilot sent them, `unsent` and `uncertain` messages with the reason and Resend, "not listening" with Wake
- [ ] show the question card: options, recommended mark, own words, keys (arrows, Space, Enter, ⌥1–9), the countdown with Take over; a key or click in the card takes over
- [ ] add offers, Open session, Stop, Start again, Close, and a draft per task saved on the server
- [ ] build Done: last 24 hours, older on request, green or red by result, summary by project with links; a finished task can be opened and continued under the same number
- [ ] keep a `finish --answer` task in Tasks, orange, until it is opened
- [ ] build Chat with an unread count
- [ ] write tests for key handling, countdown, the outdated-answer flow and the Done summary
- [ ] compare `make demo` with the article's screenshots of these screens
- [ ] run tests - must pass before task 18

### Task 18: Start and stop a hub

**Files:**
- Create: `cmd/taskhub/up.go`, `cmd/taskhub/up_test.go`
- Modify: `cmd/taskhub/main.go`

- [ ] take a lock per hub before any side effect, so two `up` calls cannot create two windows or sessions
- [ ] implement `up`: check the config, find or create the window, find or create the hub session, start the router, start the server detached, wait until it answers, open the page over the left pane
- [ ] make `up` safe to repeat: it repairs only what is missing; if the page is closed it reopens it; if everything runs it selects the hub
- [ ] before using a server that already answers, check that it reports this hub's name; a port held by another program is an error
- [ ] implement `up --all`, `up --rebind`, `down` (stops the server, leaves the agents running) and `status`
- [ ] write tests for first start, repeated start, two starts at once, changed root with and without `--rebind`, page closed, server dead, port taken, and one hub failing while `--all` still starts the other
- [ ] run tests - must pass before task 19

### Task 19: Test two hubs side by side

**Files:**
- Create: `internal/e2e/e2e_test.go`, `internal/e2e/fakes.go`

- [ ] build the binary and run two hubs against a fake `agtermctl` and a fake `claude` that calls the real hooks and commands
- [ ] test the whole path: text → router → session → stage → question → answer → finish → Done → session closed
- [ ] test separation: each hub's API, router commands, notes and database never show the other hub's tasks; an agent of one hub is refused by the other, also with `--hub`; a page with the other hub's name is refused; stopping one hub does not affect the other
- [ ] test restarts: kill the server, the router and an agent while a message is queued or claimed, a question is open and a countdown runs; every text ends as delivered or is visible to the user, and none is sent again without a click
- [ ] test an image from the "New task" box to the agent, and through `forward`
- [ ] run tests with `-race` - must pass before task 20

### Task 20: Verify acceptance criteria

- [ ] verify every item under "In this plan" in the Overview
- [ ] verify each of the 9 separation rules has a test, and list the test names in `docs/checks.md`
- [ ] verify no personal path, name or company is in any tracked file, `docs/` included: `git grep -iE "$USER|/Users/"`, plus the user's real project names
- [ ] run the full suite: `make test`, `go test -race ./...`, `make lint`
- [ ] verify test coverage is at least 80% in `internal/`, without `internal/demo`
- [ ] run one real task in a throwaway project with a test config: image, question, permission request, Stop followed by a new message, finish

### Task 21: [Final] Update documentation

- [ ] write `README.md`: what it is, requirements, config, `up`, the agterm hotkey and `on app.launched` lines, the separation rules and their limit
- [ ] update `CLAUDE.md` with commands, layout, the Runner pattern and test rules
- [ ] record the second plan's scope as items in `docs/backlog/`
- [ ] move this plan to `docs/plans/completed/`

## Post-Completion

**Personal setup** (outside the repository):
- write `~/.config/taskhub/config.toml` with the real `work` and `personal` roots
- add the hotkey to `~/.config/agterm/keymap.conf` and `on app.launched …/taskhub up --all` to `hooks.conf`
- optionally set `GH_CONFIG_DIR` or `CLAUDE_CONFIG_DIR` per hub, if work and personal use different accounts

**Manual checks:**
- use both hubs for a day; note wrong routing, missed silence and unwanted session closing
- restart agterm with tasks running and check that both hubs come back
- let the Mac's display sleep during a task start; agterm does not create a terminal while the display is asleep
