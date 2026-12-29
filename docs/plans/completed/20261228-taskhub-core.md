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
- **Sibling project**: another project by the same author is Go, with a `Makefile`, TOML config and an `execx.Runner` interface for external commands. taskhub follows the same layout. It is a reference only, not a dependency.
- **Installed**: Go 1.27.3, agterm 0.49.1 in Live sessions mode (all 24 open sessions report `backedByZmx: true`), Claude Code 2.1.358, codex.
- **Dependencies**: `modernc.org/sqlite` v1.64.0 (no cgo), `github.com/pelletier/go-toml/v2` v2.4.3, `github.com/yuin/goldmark` v1.8.8, `golang.org/x/text` v0.45.0 (composed characters, NFC). Everything else is the standard library.
- **Existing hook**: `~/.claude/settings.json` runs `mailbox-chat.py claude-hook`, which reads the agterm mailbox of every Claude pane. The hub does not use that mailbox, so the two do not compete.
- **Existing hook**: `~/.claude/hooks/agterm-ask.py` answers `AskUserQuestion` in an agterm dialog. Hub agents start without that tool and use `taskhub need`.

### Decisions made by the user

| Question | Decision |
|---|---|
| Scope | Core first, second plan for the rest |
| Tech | Go, one binary, embedded plain HTML/CSS/JS, no frontend build step |
| Separation | One process and one agterm window per hub |
| Delivery to agents | The user's text is pasted into the idle pane as a normal prompt. It can mix with a draft left there. Text not written by the user goes through hooks and names its author. No agterm mailbox |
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
| Message number in the agterm mailbox, text in SQLite | Text in SQLite. The server pastes the user's text into the idle pane; hooks read the rest from SQLite | User decision. The existing mailbox hook would compete, and Claude Code labels hook text as not from the user (`docs/checks.md`) |
| Permission dialogs read from the screen and answered by typing keys | `PermissionRequest` hook returns the decision | Documented Claude Code hook output; no screen parsing |
| End of a turn read from the Claude log | `Stop` hook input | It carries `last_assistant_message` and `background_tasks` |
| Letter lost from the mailbox is sent again | Text without proof of delivery is shown with Resend | Sending again by itself could run the same request twice |
| Direct agterm socket | `agtermctl` | Documented interface. If Task 13 measures more than 50 ms of CPU per pass, record a follow-up |

### How the hubs stay separate

1. A process or command serves exactly one hub, from `--hub` or `TASKHUB_HUB`. Without one, when the two differ, or when the name has other characters than `a-z`, `0-9` and `-`, it exits with an error before it touches a file: `work/../personal` or `PERSONAL` could otherwise reach the folder of `personal`. Only `up --all`, `status` and `serve --demo` run without a hub.
2. The database path is built from the hub name: `~/.local/share/taskhub/<hub>/hub.db`. It is not configurable, so two hubs cannot share a file.
3. The database stores its hub name, resolved root and agterm window id. The server refuses to start when the config no longer matches them, and `launch` refuses a changed root in the transaction that records its pid. `up --rebind` accepts the new values, only when no task is open and no server of this hub runs. The same transaction ends every live run, the router's included: agents of the old root or window can no longer use this database. A window that no longer exists in agterm is not a changed config: `up` makes a new one and saves its id, also with open tasks, whose sessions are then found missing. If the end of a run would reopen a finished task, because a text of the user waits, the rebind is refused too and nothing changes.
4. Config loading fails if two hubs share a window name or port, or if one root equals or contains another after symlinks are resolved. The same holds for a root and the data folder `~/.local/share/taskhub`, or any folder in it, also one that is a link and one of a hub that is no longer in the config: the agents and the router of a hub could read the databases as project files, and deleting a hub's data could delete projects. So the home folder cannot be a root. The config can change while the sessions of a hub stay in their window and root, also after `down`. So each hub saves its window id, its resolved root and the inode number of the root in `binding.json` in its data folder, and `up` and `serve` refuse a window or root that the file of another hub names, under one lock for all hubs. They read nothing else of that hub. If that root was renamed, deleted or replaced by another folder, they refuse every root, because nobody can tell where the agents of that hub work now. For the same reason they refuse another folder at the path of the hub's own root. The device number is not saved: in a test with a disk image it changed at the next mount, the inode number did not. How the user frees a window and root:
   - `down` and `up --rebind` of the hub that has them, after its config has changed. If the window, the root or the folder at the root changes, the rebind is refused, before it changes anything, while the old window still has any session, whoever opened it: the sessions of tasks, the terminals of projects that the hub opened, and the user's own ones could otherwise end up in the window of another hub. The error names these sessions, the user closes them or deletes the window in agterm, and runs the command again. A closed window must be opened or deleted first: agterm refuses `tree` for a closed one. taskhub closes no session here.
   - A hub whose window no longer exists in agterm keeps nothing. This is also the way out when a task is open and the old folder is lost.
   - A hub that is no longer in the config, for example after it was renamed, is put back there, or the user closes all sessions in its window and deletes its data folder, with its tasks.
   - To swap the windows or roots of two hubs A and B, where neither may have an open task: give A a third window or root in the config, run `down` for A, close all sessions in its window and run `up --rebind` for A; give B what A had and do the same for B; then give A what B had and do the same for A.
   - If the roots of both hubs were renamed or replaced, for example with their common parent, each hub blocks the rebind of the other, and a third root does not help. The user puts the old folders back, or closes all sessions in the old window of one hub, deletes that window in agterm, and then runs `up --rebind` for the other hub first.
5. A project is accepted only if its resolved path is inside the hub's root. A task keeps the resolved path. It is resolved again before each launch, and must still be the same.
6. Agent and router commands work only with a run id that is active in that hub's database, from the pane of that run. Agents cannot use `up`, `down` or the internal commands: `up` and `down` refuse to run where `TASKHUB_RUN` is set.
7. Every page request carries the hub name, image addresses included, and the server refuses another hub's name with 421. A page left open after ports were swapped cannot show or post anything. The demo takes a new name at each start, with characters that the config allows in no hub name.
8. Notes about other running tasks list only tasks of the same hub.
9. The router can read only the hub's root (`blockReadsOutsideWorkingDirectories`; Task 2 checks this for `Read` and for shell commands such as `cat`). Config loading refuses any option of the router command except `--model` and `--effort`: `--add-dir`, for example, could add the other hub's root.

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

Defaults: `scan_depth = 1`, the router and agent commands above, no second agent. Unknown keys are an error. The program of a command is a name in `PATH`, an absolute path or a path that starts with `~/`: another relative path would name a different file in each folder. The router command may have only `--model` and `--effort` after the program, each with a value; the agent commands are free.

### Database

Opened with `_journal_mode=WAL&_busy_timeout=5000&_txlock=immediate&_pragma=foreign_keys(1)`. Times are Unix milliseconds; agterm's `lastSelectedAt` is in seconds and is converted when read.

| Table | Main columns |
|---|---|
| `meta` | `key`, `value`: hub name, root, window id, schema version, hub-wide autopilot, `revision`, `chat_draft` (typed for the router and not sent) |
| `tasks` | `id`, `title`, `project_path`, `state`, `stage`, `phrase`, `steps` (JSON), `steps_done`, `left_min`, `left_at`, `autopilot`, `result`, `result_kind`, `reported` (the result came with `finish`), `unread`, `draft`, `draft_question` (open when the user began the draft, 0 for none), `created_at`, `finished_at` |
| `runs` | `id` (random), `task_id` (null for the router), `state` (`starting`, `active`, `ended`), `session_id`, `pane_id`, `pid`, `pid_started`, `conversation_id`, `turn` (`busy`/`idle`), `turn_no`, `turn_ended_at`, `last_words`, `background` (-1 if the end of the turn did not say what still runs), `settled_turn` (the `turn_no` whose silent end the router has judged), `asked_turn` and `notice_id` (the `turn_no` the router was asked about, and the message that asked), `waiter_pid`, `waiter_started`, `log_path`, `log_offset`, `started_at`, `closing` (it ended so that the hub can close its session, which no other run uses) |
| `messages` | `id`, `task_id`, `recipient` (`task`, `router`, `user`), `author` (`user`, `agent`, `router`, `autopilot`, `system`), `kind` (`text`, `stage`, `step`, `question`, `answer`, `result`, `note`), `body`, `source_id` (the user's original message), `question_id`, `offer_id`, `idle_only`, `run_id` (set when it is sent), `prompt_id`, `state`, `resend` (the user clicked Resend for the current delivery), `reopened` (that Resend reopened the task), `expired` (an `idle_only` text that was meant for something that is over: the task was finished or moved, or a new turn started after a silent stop), `handled` (`yes`, `no`, `dismissed`; only for the user's texts to the router), `reason`, `send_key` (unique, chosen by the page for each text), `created_at` |
| `deliveries` | `id`, `message_id`, `run_id`, `way` (`launch`, `paste`, `wake`, `tool`), `phase` (`paste pending`, `pasted`, `return pending`; only for `paste`), `text` (what Claude must report), `receipt` (random, only for `wake` and `tool`), `prompt_id` (only for `launch` and `paste`, set by the prompt that proves it), `state` (`open`, `delivered`, `uncertain`, `closed`), `started_at` |
| `questions` | `id`, `task_id`, `run_id`, `turn_no` (of the run, when it was asked), `source` (`need`, `permission`, `silence`, `router`), `text`, `options` (JSON), `recommended`, `state` (`open`, `answered`, `closed`), `answer`, `answered_by`, `auto_at`, `held`, `opened_at`, `resolved_at` (when it was answered or closed); source `router` is an `ask` to the agent, all others are questions to the user; for a permission request also `hook_pid`, `hook_started`, `agent_id` (empty for the main agent), `prompt_id`, `tool`, `input` (JSON with sorted keys), `ran` (allowed in the hub, and the end of its tool call was seen) |
| `offers` | `id`, `task_id`, `run_id`, `question_id` (the task's newest `need` or `silence` at that time, open or not, if any; if it is still open, the offer answers it), `message_id` (the user's original), `text`, `state` (`open`, `sent`, `dismissed`, `expired`) |
| `actions` | `id`, `message_id` (null only for a `say` that answers no message), `action`, `target`, `text`, `result` (JSON), `created_at`: what the router did |
| `attachments` | `id`, `message_id` (null until the text is sent), `position`, `name`, `mime`, `path` (inside the hub's data folder), `created_at` |
| `estimates` | `task_id`, `given_min`, `given_at`: what the agent reported, before correction |
| `pauses` | `task_id`, `started_at`, `ended_at`: when the task was done, lost or moved, until it was reopened |

- **Task states**: `new` → `opening` → `running` → `done`. Side states: `lost` (session gone before a result), `moved` (another session took the work). `done`, `lost` and `moved` can go back to `new` through a follow-up or Start again, with the same number and conversation.
- **Message states**: `shown`, `queued`, `sending`, `delivered`, `uncertain`, `unsent` (only `idle_only` texts, an `ask` and a notice about a silent stop; after Discard it may have been read, so the page says "Discarded · delivery unknown" instead of "Not sent", and for a text of the hub or autopilot "Delivery unknown"), and `checking` for a terminal prompt whose author is not confirmed yet.
- **Deliveries**: one row per attempt to send one message, saved before anything is sent. Unique indexes allow one unresolved delivery (`open` or `uncertain`) per run, so a paste and a wake never overlap, and one per message, so a retry in a new run must close the old one. `closed` means replaced by Resend, an `uncertain` notice whose stop is over or a text that the user discarded (the message is `unsent`), or never sent because Claude could not be started; then the message is `queued` again and has no `run_id`, also when the delivery was already `uncertain`.
- **Attachments** belong to the user's original message, from the moment the text is sent. Copies made by `start`, `forward` and an offer find them through `source_id`. Uploads that are not sent are deleted after a day.
- **"Needs you"** is not stored. It means the task has an open question to the user, an open offer, or an unread `--answer` result.
- **Runs**: each start of Claude is a run with its own id, passed as `TASKHUB_RUN`. Every hook and command checks that its run is active, and that pane and conversation match. Late events of an older run are ignored. Compaction does not end a run. Before its launch a run gets a new id with each restart of its pane, see "Launch".
- **End of a run**: one transaction, the same for `/clear`, a dead pid, a missing session, Automatic close, a replacement and `up --rebind` (which does not read the log). An `open` delivery becomes `delivered` if the log has proof, otherwise `uncertain`, which does not block the next run. If the engine or a hook has saved lines of the log since the caller read it, or the caller did not know the log's path yet, the transaction is refused, also when the caller has read nothing, and the caller reads the rest first: nobody reads the log of an ended run. Open questions close, offers expire, and waiting `idle_only` texts and `ask` requests become `unsent`: they were meant for this run only. A task without a result becomes `lost`. A closed task for which the user's own text is still `queued`, or waits after Resend, goes back to `new`, so that a new session takes the text; its result stays in the conversation. Other waiting texts go to the next run of that task or of the router; the task offers Start again.
- **Revision**: triggers on every table raise `meta.revision` in the same transaction as the change. State is read together with its revision, which is a part of the `ETag`.

### Delivery of a message

Observed behaviour and the tested rules are in `docs/checks.md`.

**The user's text and other text go different ways.** `author` decides: only `user` counts as the user's text. A click on an answer or on an offer is the user's.

| | Agent idle | Agent busy |
|---|---|---|
| Written by the user | The server pastes it | `hook tool` |
| Written by autopilot, the router, another agent or the hub | `hook wait` | `hook tool` |

One delivery carries one message, always the oldest that is `queued`, or `uncertain` with `resend` set. If it cannot go, the later ones wait too. Only the hub's note that another task has started goes after all others: without a live waiter it would hold up the user's texts. While the run has an `uncertain` message, only that one can go, after Resend, also when an older one waits again. A text for the router that goes back into the queue by Send again never goes through `hook tool`: only a prompt gets the list of the actions already done.

**`idle_only`** is set on answers and on texts sent from an offer, because they can be an approval. They never go through `hook tool`. The answer's question or the offer names the run and the question the text is meant for. If that run ended or the task got another question (a `need` or the last words of a silent agent, not a permission request) before the text was sent, it becomes `unsent` with the reason, and the page can put it back into the input box. The same happens when the task is finished or moved, by the agent or by `settle`: every waiting `idle_only` text becomes `unsent` at once. One that is already being pasted gets no Return, and an `uncertain` one has no Resend, also after the task is reopened. The hub's note that a session continues a task is also `idle_only`, because it is for one run, see "Start again without a text". An answer to a `silence` question, given directly or through an offer, is treated in the same way as soon as another text starts the next turn of the run.

**The user's words come first.** An `idle_only` text that is not the user's tells the agent what to do. It may not reach the agent after newer words of the user. The selection of the next message, which every claim uses, and one function for the user's words keep this rule:
- While a text of the user waits, or a newer prompt in the terminal has no confirmed author, it waits. A prompt of a program changes nothing.
- When a text of the user is claimed, or the log names him as the author of a prompt, it is withdrawn in the same transaction. One that is already `uncertain` can no longer be sent again.
- One that is `uncertain` can no longer be sent again either while a text of the user waits, also after a click on Resend. Otherwise the agent would get the old instruction first and act on it. His text goes after "It arrived" or Discard. The user's own texts are never withdrawn.

| Text that is not the user's | When the user's words come first |
|---|---|
| Answer of autopilot | Withdrawn: `unsent` with the reason. Its question is open again and held, or closed if the agent has asked another one. The page and the journal show the answer as not sent |
| Note that the session continues a task | Deleted. The agent has its facts from the first prompt of the run, see "What belongs to a prompt" |
| Question of the router (`ask`) | Still sent: the user's message in Chat waits for the reply. The text says that it changes nothing about what the user said |
| Note that another task has started | Still sent: a fact |
| The router's note to a new task | Not a message of its own: it goes with the facts of the user's first prompt in a run, also of a later run |
| Reply of an agent, to the router | Still sent: the router has asked for it |
| Notice about a silent stop, to the router | Not sent any more once the agent has started another turn or a text for it waits |

**Text of the user**
1. On save the server changes only what Claude Code would change too: CRLF to LF, a tab to four spaces, no invisible or control characters (a zero-width joiner stays between two emoji), then composed characters (NFC), no blank lines at the start, no white space at the end. What is stored is what the page shows and what is pasted.
2. A text or `--part` that starts with `!` is refused with the reason: Claude Code would run it as a shell command.

**Paste (idle)**. The server is the only one that pastes, without additions.
1. Checks: the run is active and has sent `SessionStart`; its session and pane are in the tree; Claude's pid is alive and has the terminal (`ps -o pgid=,tpgid=` gives two equal numbers); the turn is idle; the run has no other unresolved delivery; no question of a subagent is open; the input line is empty. What the database and the tree know is checked before a program is started.
2. The input line is empty only if the box between the last two rules of the screen is exactly `❯` and a no-break space, and the cursor is in column 2. Anything else counts as not empty: a dialog, a menu, an unknown layout.
3. If a check fails, nothing changes. The page says why the text waits, with Open session. The hub never clears a draft and never sends Esc, Ctrl-U or Return to clean up. After an input line was not empty, the server looks at it again only 10 s later, because each look starts three programs: a text can wait up to about 11 s after the draft was deleted. It looks at once when another text is first, the number of waiting texts or the turn has changed, another reason was shown in between, the user clicks Resend, or the server was restarted.
4. In one write transaction the message becomes `sending`, with a delivery in phase `paste pending`. Then `session paste --stdin` with window, session and pane id, then phase `pasted`.
5. Within 3 s the input line must show this text, and the checks for run, pid, turn and questions must pass again. White space counts too: a line may end without a newline in the text only where the next word did not fit. For a text of more than three lines or 800 UTF-16 units one marker `[Pasted text #N +M lines]` with the text's number of lines also counts; it does not prove the text, only the proof in step 6 does. Of a long text fullscreen shows only the last lines: they count if the screen says that lines above are hidden, nothing is hidden below, all visible lines are the end of the text, and the cursor is behind its last character. If the text is only a command name, the command menu must select exactly this name (not a shortened one) or say that nothing matches this text, because Return completes a partial name. Then phase `return pending`, then Return as a separate call. Otherwise no Return: the message becomes `uncertain`. `hook prompt` does the same at once when any turn starts before phase `return pending`, because the prompt can be an earlier attempt that arrives late, and its turn can end before the server looks again. The text stays in the input line.
6. **Proof**: `hook prompt` receives exactly the text of the run's one unresolved delivery, which for a paste must be in phase `return pending` or `uncertain`. It first removes the `<pasted_content>` tags that Claude Code puts around a long paste. It marks the message `delivered` and the turn `busy` in one transaction. It ends before its turn starts, so it cannot confirm a later paste of the same text.

**Hook text**
1. `taskhub hook wait` runs with `asyncRewake` and `timeout: 2000000` (the value the agterm recipe uses) from `SessionStart`, `UserPromptSubmit`, `PostToolUse` and `Stop`. It exits at once if this run already has a live waiter. A saved process counts as live only if its pid and its start time match, because the system uses a pid again. If the system cannot say whether it still exists, it counts as live. The same check finds a permission question whose hook ended. It also exits at once for a call that carries `agent_id`: the main agent's own events start a waiter. Otherwise it checks the database every 300 ms. If the turn is idle, the run has no other unresolved delivery and the first message is not the user's, it claims that message, prints it to stderr and exits with code 2, which starts a new turn. It does not change `turn`: the `hook prompt` of the new turn does.
2. `hook tool` (`PostToolUse`, synchronous) prints the first message as `additionalContext`, one per tool call. It skips calls that carry `agent_id`, so a subagent never takes the text. It takes nothing while the run has another unresolved delivery. A text whose complete output is over 10,000 UTF-16 units waits until the agent is idle: Claude Code cuts longer text.
3. Every text names its author. Tested wordings: `The user wrote in taskhub: "…"`, `Note from the taskhub router (an agent, not the user): …`, `taskhub autopilot answered your question: "…". The user switched autopilot on for this task; the user did not write this answer.` For the user's text, the message number and image paths follow as a separate line. No text tells the model to disregard Claude Code's label or to take hook text as an approval.
4. The output ends with `(taskhub receipt <random>)`, new for each delivery.
5. **Proof**: a log line of this run's conversation, after `log_offset`, that holds the complete text with its receipt. For a wake it is `type: user` with `origin.kind: task-notification`. For `hook tool` it is an attachment `hook_additional_context` with `hookEvent: PostToolUse`, read from `content`. Raw hook output, `rendered` and all other lines prove nothing. `log_offset` moves in the same transaction that stores what was read.
6. Text waiting for `hook wait` while the agent is idle and has no live waiter: the page shows "The agent is not listening", with Open session.

**No proof.** After 30 s, or when the run ends first, the message becomes `uncertain`. After a restart the server does not continue an `open` delivery: it takes the proof if there is one, otherwise the message becomes `uncertain`. A log that cannot be read is reported and does not hold up the other runs. A proof that comes later still makes it `delivered`.
- While a run has an `uncertain` delivery, nothing else is sent to it.
- The page shows "May not have been read" with the text, Open session, Resend and "It arrived", which makes it `delivered`. A text that may no longer be sent has Discard instead of Resend: the delivery becomes `closed` and the message `unsent`, with a reason that does not claim that it was not read. Later texts can go then. Until the click, a late proof still makes it `delivered`.
- Resend, "It arrived" and Discard name the delivery that the page shows. They are refused if it is not the message's `uncertain` delivery, so a click counts for one attempt and a repeated request does nothing.
- Resend sets `resend`; it is cleared when the delivery is replaced or settled. When all other checks pass, one transaction closes the old delivery and opens the new one. Until then the message stays `uncertain`, so text still in the input line is not sent twice. That transaction also reopens a closed task, as each claim of a user's text does: until then a proof or "It arrived" can settle the message, and the result must stay. If the task has no live run, or its run ends while `resend` is set, the task reopens at that moment, so that a new session takes the text. From then on "It arrived" is refused, but only if this Resend reopened the task: the result is gone, and the new session would have nothing to do. If another text of the user waits when the run ends, that text reopens the task, and "It arrived" still works for this one. A late proof cannot come either, because hooks of an ended run are refused. The user's text is never resent through `hook tool`. An `idle_only` text or an `ask` has Discard, but no Resend, once it may no longer be sent.
- Claude Code runs commands such as `/compact` and `/clear` without `UserPromptSubmit`, so these texts always end here.

This promises that no text is sent twice without a click and that none disappears silently. It does not promise that a paste never mixes with a key pressed at the same moment: agterm has no "paste only if empty". Such a mix is found by the proof and shown as `uncertain`.

**First message.** `taskhub launch` claims the task's first message (`way: launch`) and passes the user's words alone as Claude's first prompt, so a leading `/skill` works. The proof is the same as for a paste. If the first message is not the user's, or there is none, Claude starts without a prompt.

**Start again without a text.** `SessionStart` of a later run of a task queues a note of the hub if this run got no text and none of the user waits: the user clicked Start again, this session continues task #N, and which other tasks run. `HookText` adds to run `taskhub history` first. The note wakes the idle agent through `hook wait` and is never pasted. It goes before notes about other tasks, but not while a text of the user is `uncertain`: the user decides first. Words of the user that reach the agent before the note delete it, see "The user's words come first". The note never has Resend. While its run lives, an `uncertain` one has "It arrived" and Discard. When the run ends, it becomes `unsent` as one that may have been read, because the next session gets its own. While the note waits, the stop of the agent is not judged as silent.

**What belongs to a prompt.** When `hook prompt` recognises a delivered text, it returns `additionalContext` with facts from the hub. For the router: the message number, the number of images, and the actions already done for this message, where an offer that must be made again is marked as not done. For a task agent, with a text of the user: image paths, and with the first text of a run the router's note, the list of other running tasks in this hub, and for a continued task the instruction to run `taskhub history`. The first prompt of a later run that is no such text, typed in the terminal or sent by a program, gets only facts: an earlier session has worked on the task, `taskhub history` shows its conversation, and which other tasks run. It asks for nothing, because its author is not known. The wake with the note of "Start again without a text" gets none: the note says it. So one rule covers every order of texts: the first prompt of a later run names the earlier session, and `hook tool` adds nothing to a text of the user that could delay or cut it. Only the note tells the agent to go on, and `agent.md` says so. The router's note names the router as its author. The lists of images and tasks are cut so that all of it fits into 10,000 UTF-16 units. The instruction and the note always stay whole, and a cut list of images names `taskhub history` for the rest. If the hook dies before it returns them, a task agent can still read them with `taskhub history`.

### Answers

- An answer is one transaction: the question must be `open` and not replaced; it becomes `answered`, and exactly one answer message is created (unique on `question_id`, not counting `unsent` ones: after a withdrawn answer of autopilot the user can answer). A second click, a hold and the autopilot all use the same check, so only the first wins. An offer made while a `need` or `silence` question is open belongs to that question: a click on it answers the question in the same transaction, and any answer expires the question's other offers. An offer made with no open question answers none.
- A clicked option is sent without `(Recommended)`. `need` refuses options that start with `!` or `/`, because a click would run them as a command. An answer by autopilot goes through a hook and says so.
- Both tested models used an autopilot answer to an ordinary question, and refused a "yes, push it" from autopilot or the router. `agent.md` tells the agent to ask for push, merge and publishing without a recommended answer, so autopilot does not answer such a question at all.
- A new `need` closes the task's older `need`, and so does the end of the task (`finish`, `moved` or `settle`): an answer after the result would have no work to go to. A `silence` question also closes when a new turn of its run starts, for example after the user wrote in the terminal: its last words are out of date. Its open offers expire in the same transaction, and an answer that has not started this turn may not be sent any more. An answer to a `need` stays valid, because the agent asked for it. The next silent stop is asked about again. Each question is also an entry in the conversation, with its images. An answer that arrives for a closed question goes back to the input box with the new question.
- A permission question belongs to one hook process, which reads the answer from its own question id. Nothing is delivered: the conversation gets the answer as a `shown` entry. Several can be open at once.
- A permission question closes when its hook process ends, or when a later event shows that the user answered in the terminal. `PostToolUse` and `PostToolUseFailure` match on `agent_id`, `prompt_id`, `tool` and `input`. `Stop`, `StopFailure` and `Interrupt` close only those of the main agent, `SubagentStop` only those of its `agent_id`. Claude Code does not end the hook after a Yes in the terminal, so the hook exits by itself when its question is closed. An allowed request stays a possible match until the end of a tool call was counted for it (`ran`), because its tool can still run when an identical request opens. A refused one stays a possible match too: the No can have come after a Yes in the terminal, and nothing tells whether the tool was stopped. If several identical requests of one agent are possible matches and not all of them were allowed, nothing tells which one ran: none closes and no note is written, and they close when their hook process or that agent ends.
- After a Yes in the terminal a No from the hub has no effect. If the tool runs after a No, and no other request can be meant, the page says "It was already allowed in the terminal".
- "Don't ask again" options come only from suggestions of type `addRules`, `addDirectories` or `setMode` with destination `session` or `localSettings`, and `addDirectories` only for directories inside the hub's root. Other suggestions are left out, because they could affect both hubs. Each option shows its rule or directory and where it is saved: "this session" or "this repository". A directory is shown and allowed by its path without symlinks. It is checked again after the answer: if the suggestion now leads to another directory, the request is denied.

### Router messages

- Text for the router has recipient `router` and is delivered the same way as text for a task: the user's text by paste below the hub's page, an agent's reply through a hook.
- Each router action names the user's message it belongs to; only a `say` that answers no message leaves it out. The action and its effect are stored in one transaction. A repeat with the same message, target and text returns the earlier result. So does `forward` if the task already has the same words from this message from `start`. Words that were offered under a task go there only by the user's click: `forward` is refused if its words overlap the offered ones in the user's message, whatever became of the offer, and `offer` is refused if its words overlap those that `start` or `forward` gave the task. If a piece stands in the message more than once, each place counts, but not one inside a longer word ("ok" in "token") unless there is no other. Separate parts, one for the work and one for the approval, both pass. `offer` makes a new offer if the earlier one expired, or if its text became `unsent` after the click. `settle` answers the hub about a task and names no message, so it is not in `actions`.
- `settle` names the task and the stop that the router was asked about, for example `K7QWXZ-3`: the first 6 characters of the run id and `turn_no`. It is refused if that is not the last stop of the task's run, or if this stop may not be judged. One function in `internal/store` decides the second part, for the engine too: the task's run is active and idle and has ended a turn, `settled_turn` is not this turn, no question to the user is open, no other text for the agent is on the way (a waiting note that another task has started does not count), and there is no background work or the turn ended at least 10 minutes ago.
- A question and a result use the router's text, or the agent's last words, and name the author. A result gets the kind `answer`, so it stays unread: nobody has said that the work succeeded. `waiting` sets the stage, `working` changes nothing in the task. Each sets `settled_turn`.
- An action, `done` included, is refused for a message that was never sent to the router, so a mistyped number does no work. A paste without proof counts as sent only from phase `return pending`.
- `taskhub done MSG` is the router's last command for each user message. Only it sets `handled` to `yes`. Actions do not: they only prevent repeats, and an earlier attempt may have left some.
- When the router's turn ends in any way, or its run ends, each `delivered` user message without `done` gets `handled` = `no`. The same check runs when a proof or "It arrived" comes after the end of the turn. Nothing is judged while any turn of the router runs, because a later run can work on the reply to an `ask`.
- A message is not judged while an `ask` made for it is open, or while the reply has not reached the router. Chat then shows "Waiting for a reply from task N" with Dismiss. `done` is refused while the `ask` is open and until every reply for the message is `delivered`: only the proof of that reply counts, not an answer to the user. If the agent's run ends without a reply, the message gets `no`.
- `done` is also refused for a message that waits to be sent again. It works in a later run of the router, because a reply can arrive there, and it changes `no` to `yes`.
- For a `delivered` message with `no`, Chat shows "The router did not finish this" with the actions already done, Send again and Dismiss. Nothing is repeated by itself. Send again puts the same message back into the queue, and it waits for the paste, also while the router works. A new delivery clears `handled`.
- `ask` opens a request with its own number (a question with source `router`) and the agent replies with `taskhub reply N 'text'`. The reply proves that the request was read: in one transaction it settles the request's delivery and clears a pending Resend. A reply to a request that was not sent to this run yet is refused and changes nothing. A request whose question is no longer open is not sent. The request and the reply name the user's message in `source_id`. The reply goes to the router with the number of the user's message, and the router then calls `answer` and `done`.
- `start`, `forward` and `offer` accept only messages written by the user. A part cut out of a longer message is shown with a link to the full text.
- `offer` needs a task with an active run. An offer expires when the task gets a new question, a new run or a result, or when the question it was made for is answered. A click creates one message (unique on `offer_id`).

### Launch

1. Resolve the project path again and check that it is inside the root and still the same.
2. Save a run in state `starting`, then `agtermctl session new --parent <project session> --cwd <project> --name <title #N> --no-select --json`, then save the session id at once, then read the pane id from the tree (it is missing until the terminal exists), then save both. A run that reuses a session saves them too.
3. Only after that: give the run a new id, then `agtermctl session restart --target <id> --pane-id <pane> --command "exec '<path>/taskhub' --hub work launch task 12 <run id>"`.

`exec` replaces the shell. When Claude exits, the pane closes, so pasted text can never run in a shell. The router's pane lies under the hub's page and must stay open. Its line is `exec /bin/sh -c "'<path>/taskhub' --hub work launch router <run id>; exec tail -f /dev/null"`: after Claude's exit the pane ignores input until the engine restarts the router in it.

After a crash between these steps, and for a later run, the engine uses the session that was saved last for the task, if the tree still has it. Otherwise it opens a new one. It never looks for a session by name: another companion can have the same one, and a restart would end the work in it. If the reply to `session new` is lost, an unused companion with the same name stays.

The reply to a restart can be lost although the restart worked. So a run whose Claude was already launched is not restarted, and the new id in step 3 makes a late launch line of an earlier restart useless.

A run without `SessionStart` ends after 60 s with the reason, for example when Claude asks whether the folder is trusted. This end, and the one after the last failed attempt, change nothing if Claude was launched or has started since the pass read the run. Start again and a router restart end the old run and restart its pane, also when the old Claude is still alive after `/clear`.

The command line holds only fixed words, the hub name, a number and the run id. The binary's path is the only quoted part; `up` and `launch` refuse a path that contains a quote, `$`, a backtick, a backslash or `*` (in a permission rule it would match any text). `launch` works only in the pane saved for the run; without a saved pane it refuses. It records its pid, sets `TASKHUB_HUB`, `TASKHUB_RUN` and the hub's `env` (which may not set `TASKHUB_*`, `AGTERM_*` or `HOME`: taskhub finds its config and database through `HOME`), finds the program in the `PATH` of that environment, without its relative folders, then replaces itself with Claude (`syscall.Exec`), so the recorded pid is Claude's:

```
claude <config flags> --settings <data>/agent-settings.json \
  --append-system-prompt-file <data>/agent.md \
  --disallowedTools=AskUserQuestion --name '<title>' -- '<the user's words>'
```

`--disallowedTools=` needs the `=` form: the flag takes a list and would otherwise swallow the prompt.

**Permission for reports.** Outside auto mode Claude Code asks before each shell command, so every report would stop the agent. `agent-settings.json`, which only sessions of the hub use, therefore has allow rules for the agent's report commands of this binary and this hub, for reading the user's images of this hub, which would ask each time too, and for nothing else:

```
Bash('<path>/taskhub' --hub work stage *)      also plan, need, finish, moved, reply
Bash('<path>/taskhub' --hub work history)
Read(/<data>/images/**)
```

`<data>` starts with a slash, so the last rule has two: the docs' form for an absolute path. It allows no writing, and no file that a symlink in the folder leads to elsewhere. If the data folder itself is behind a symlink, Claude Code asks as before.

A `Bash` rule compares the text of the command, quotes included, so `agent.md` and the texts of the hooks give the commands in exactly this form. By the [permission docs](https://code.claude.com/docs/en/permissions), `*` matches any text, parentheses in a rule are literal, and Claude Code splits a command at `&&`, `||`, `;`, `|`, `|&`, `&` and newlines and needs a permission for each part, so a second command does not pass with a report. The docs do not say how quotes and `$(…)` inside an argument are handled. Checked live (`docs/checks.md`): `$(…)`, backticks, `<(…)`, a second command and a redirection all ask. Claude Code also asks for two harmless texts, whatever the quotes: one where a line after the first starts with `#`, and one with a backslash before a space. `agent.md` and `router.md` tell the agents to avoid both. The router passes a message with one destination and one action whole, without `--part`, so a limit further down always comes with the work. If a message needs parts and one of them has such a text, the router passes on nothing and asks the user to send each part as a message of its own.

**Router.** It starts in the hub's root, without a prompt: its texts come by paste and through hooks.

```
claude --model opus --effort low --permission-mode dontAsk --setting-sources '' --strict-mcp-config \
  --tools Bash,Read,Grep,Glob --settings <data>/router-settings.json \
  --append-system-prompt-file <data>/router.md
```

`dontAsk` refuses every call that no rule allows. The allow rules have the same form as the agent's: `tasks` and `projects` without arguments, and `show`, `history`, `start`, `forward`, `offer`, `answer`, `say`, `ask`, `done` and `settle` with ` *`. `--strict-mcp-config` leaves out the user's MCP servers.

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
| router | `answer MSG 'text'`, `say 'text' [--msg MSG]` | Write in Chat |
| router | `ask MSG TASK 'question'` | Ask the task's agent |
| router | `done MSG` | The user's message is finished; always the last command for it |
| router | `settle TASK STOP question\|result\|waiting\|working ['text']` | Say what a silent stop means; `STOP` comes from the hub's notice |
| Claude | `hook wait\|start\|tool\|stop\|prompt\|permission\|interrupt` | Hook handlers; `hook stop` also handles `StopFailure` and `SubagentStop` |
| server | `serve`, `launch task N RUN`, `launch router RUN` | Internal |

- A report about a closed task (`stage`, `plan`, `need`, `finish`) reopens it: its agent works again, for example after a prompt in the terminal. `moved` is refused then, so a result stays.
- Flags may stand before or after the texts. Every other argument stays as it is, also with a dash at its start. Only a single word that looks like a flag (`--force`) is refused, with the hint to put `--` before the texts. After `--` everything is a text.
- `history` shows only what the user has seen as an entry (`shown`) or what is proven to have arrived, to the agent and to the router. All other texts are left out with their images, also `sending` and `uncertain` ones: an agent that read them there would act on an approval before the checks for sending, or although they refused it, and the router would get an agent's reply twice. The page shows them.
- `need --image` refuses a file that is, after symlinks are resolved, in the data folder of another hub. The router names a task, an agent sees only its own.
- Agent commands take no task number. They find the task from `TASKHUB_RUN`, and check `AGTERM_PANE_ID` and `CLAUDE_CODE_SESSION_ID`.
- `--part` must be an exact piece of the user's message, otherwise the command fails, and the error warns against leaving out `--part` instead. The router cannot add words in the user's name.
- `--note` is shown and delivered as the router's note, separate from the user's words. It has at most 2,000 characters.

### One pass (every 1.5 s)

```
if no task is open, no session waits to be closed, no text for the router waits or is being sent,
   no hook text for the router is without proof, and the router's run is alive: stop here
tree = agterm.tree()          (failed read -> change nothing in this pass)
open sessions for new tasks (at most 3 attempts, then lost with the reason)
for each starting or active run, the router's included:
  read new assistant text, receipts and prompt authors from the Claude log
  recorded pid dead or session gone           -> end the run
  open delivery without proof for 30 s        -> uncertain
  user's text first in the queue, idle        -> check and paste, or show why not
  other text first, idle, no live waiter      -> "not listening"
  permission question whose hook process ended -> close it
  autopilot: set auto_at, answer when it is reached
  silent stop, see "Router messages"           -> ask the router to settle, with the task and the stop
  router silent for 60 s                       -> show the last words as a question
close sessions of finished tasks
start the router if it has no starting or active run
set the hub's status in the sidebar
```

A new message and an answer start a pass at once.

- **Silent stop**: the notice to the router is not sent any more once the stop is judged or the agent works again. The 60 s count from the notice, also while the router is busy or not running. A notice that became `uncertain` is given up when its stop is over, so it does not hold up Chat. The stop is handled also while the log cannot be read, and permission questions whose hook ended are closed before; then nothing is sent and no session closes.
- **Autopilot** counts down only while a `need` with a recommended answer is open, nobody holds it and no offer waits for the user's click, because the offer has the user's own answer. Words of the user that reach the agent after the question another way than as its answer (typed in the terminal, sent from the page, passed on with `forward`) hold it too, also when autopilot is switched on later: he took over. The question stays open, and opens again if autopilot has answered it but the agent does not have the answer yet. While such a text still waits, or the author of a prompt after the question is not known yet, nothing counts down. A key, a click or typing for such a `need` holds it at once, also while nothing counts down yet. When the server starts, each countdown starts again: without a server nobody could take over. When autopilot is switched off for the task and the hub, the countdown ends in the same transaction.
- **Router restart**: only in the session that was saved last for the router, so not before `up` has saved it and not after it was closed. After 3 starts within 10 minutes Chat says when the next one follows. A restart of a pane closes the page over it, so the engine opens the hub's page again after each start of the router. It tries in each pass until the page is there, but only once the launch is known or given up: a restart whose reply was lost can still close the page. After that the user may close it, and only the next start of the router or `up` opens it again. agterm forgets the browser storage of a closed page, so the hub also keeps the draft for the router. The page also covers the question whether the user trusts the hub's folder, so Chat then says to answer it in another terminal.
- **Automatic close** needs all of: `finish` was called, the turn ended after it, no background or scheduled work (after an interrupt or a failed turn this is not known, so the session stays open), no waiting text, no open question or offer, no unresolved delivery, no companion of its own, no pane that the hub did not make, no other device that shows it, the session was never selected since its launch (`lastSelectedAt` is missing and `active` is false; agterm leaves the field out until the first selection), `activePanes` is empty, and there is no second pane. agterm reports only that an agent says it works, never that it is idle, so a session with a second agent stays open with a Close button. The run ends 5 s or more after the turn, because its log is not read after that; whether Claude writes its last words later than the end of the turn was not measured. The tree is read again, then one transaction checks the database again and ends the run: a text that comes later opens a new session, and an `ask` is refused. The transaction can wait for another writer, so the tree is read once more, and only then the session is closed. Between this last look and the close command a change is not noticed: agterm has no close with a condition. If the session is not in the tree, or anything else is unclear, it stays open with a Close button. The same happens if the close command fails or the server stops before it; no later run uses that session, and hooks from it are ignored. Closing uses `--undoable`.
- **Stop** sends Esc to the main agent only. The second agent keeps running, and the page says so.
- **Silence is never success**: only `finish`, or a `settle … result` by the router, ends a task.

### Progress bar

- Share done = time worked ÷ (time worked + corrected minutes left). Time worked counts from the start of the task and leaves out the time spent waiting for the user: the union of the times from `opened_at` to `resolved_at` (or now) of the task's questions to the user, so questions open at once count once. The time in which the task was closed (`pauses`) is left out in the same way. One function in `internal/store` computes it (Task 10), for the correction and for the page.
- The page moves the bar every second between reports, up to 95%. It never moves back unless the agent reports more minutes than before.
- Correction: the median of real ÷ estimated time over this hub's last 30 finished tasks with an estimate, once there are 5. A task counts with its first estimate above 0 minutes, up to the first result after it, without the time spent waiting for the user.
- Without `--left`, the bar shows finished steps.

### HTTP API (127.0.0.1 only)

| Route | Purpose |
|---|---|
| `GET /api/state` | Tasks, counts, journal, chat. `ETag` holds the database revision and the time at which the first task or journal entry gets older than a day; `304` when the revision is the same and this time has not come. Tasks closed more than a day ago come only with `?all=1` |
| `GET /api/tasks/{id}` | One task's conversation, also with `ETag` |
| `POST /api/send` | Text with the ids of its images, to the router, or to a task if `task` is set. 400 with the reason if it starts with `!`. `key` is random and new for each text: a repeated request with the same key sends nothing and returns the first message. Without an answer, or with a 5xx one, the page does not know whether the text arrived: it keeps the text with its key, also over a reload, and offers only Send again with the same request, or Change it with a warning. If the browser has no room to keep it, nothing is sent. The text clears the draft, of the task or of the router, only if the draft is the same text and was not begun for a question. The page saves the draft before it sends, so a page that is opened after a lost answer shows the text only if it has not arrived; its images must then be added again |
| `POST /api/questions/{id}/answer`, `…/hold` | Answer, which clears the task's draft only if it is the same text for the same question; take over from autopilot |
| `POST /api/offers/{id}/send`, `…/dismiss` | Approvals waiting for a click |
| `POST /api/tasks/{id}/{action}` | `stop`, `restart`, `close`, `open`, `autopilot`, `draft`, `read`. A click counts only for what the page showed: `stop` names the run and its turn, `restart` and `close` the last run with its turn (number, busy or idle) and the task's state, `read` the time of the result. Otherwise 409. `draft` carries the text and the `question` it was begun for: when the user sends it and the task asks something else by then, the page warns first. A text begun before the page has the conversation counts as begun for none. The page keeps a draft in `sessionStorage` until the hub has saved it, and saves it at the latest 0.4 s after a key, also while the user types on: agterm ends a page without `pagehide` |
| `POST /api/messages/{id}/resend`, `…/arrived`, `…/discard`, `…/dismiss` | Send an `uncertain` message again, or one the router did not finish; mark an `uncertain` one as read; discard an `uncertain` one that may no longer be sent; dismiss an unfinished one or one that waits for a reply. Send again is `resend` with `unfinished: true`, so that a late click on Resend does not count as Send again. Each carries the id of the delivery shown on the page. 409 if the message has a newer delivery, or no longer has the state the button is for |
| `POST /api/autopilot` | Hub-wide autopilot |
| `POST /api/chat/draft` | The text typed for the router, saved like a task's draft. `GET /api/state` returns it as `chat_draft` |
| `POST /api/chat/read` | Chat was read up to `message`. It only moves forward |
| `POST /api/attachments`, `GET /attachments/{hub}/{id}` | Images only: the body is the image, `?name=` its name for display. 421 for another hub's name, before anything is read |

Any web page in the user's browser can send requests to a local port, and here a request can start an agent. So the server checks that `Host` is `127.0.0.1:<port>`, and rejects cross-origin requests, reads too, with `http.CrossOriginProtection`. Every `/api` request must also carry `X-Taskhub-Hub` with this hub's name. An image element cannot send a header, so image addresses hold the name. Agent text becomes HTML on the server through goldmark. Tags in it are shown as text, only links to `http`, `https` and `mailto` stay links, and an image becomes a link. And a `Content-Security-Policy` allows only the hub's own scripts.

## What Goes Where

- **Implementation Steps**: everything inside this repository.
- **Post-Completion**: personal config, hotkey and hook lines in `~/.config/agterm`, a real day of use.

## Implementation Steps

### Task 1: Set up the Go project

**Files:**
- Create: `go.mod`, `Makefile`, `.gitignore`, `.golangci.yml`, `CLAUDE.md`
- Create: `cmd/taskhub/main.go`, `cmd/taskhub/main_test.go`
- Create: `internal/execx/execx.go`, `internal/execx/execx_test.go`

- [x] create module `github.com/asphodel-labs/taskhub` and `make build`, `make test`, `make lint`, `make demo` targets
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
- [x] an `asyncRewake` hook given through `--settings` wakes an idle Claude with the stderr text; the hooks from the user's settings, `mailbox-chat.py` included, still run ⚠️ the wake works, but models refuse the user's text that comes this way: the user's text is pasted instead
- [x] the mark `[taskhub message N]` appears in the Claude log for all three ways: first prompt, wake, `additionalContext`. If not, choose another proof of delivery before Task 5 ⚠️ it does, but over 10,000 characters `additionalContext` is cut while the mark stays in the raw hook output: Delivery, Tasks 8 and 13 changed. ➕ The mark was replaced by the exact text and a random receipt
- [x] whether a waiter survives: Esc right after a wake, Esc during a tool call, a failed turn, compaction, `/clear`, and its own timeout (test with a 5 s timeout) (it survives all but the timeout; a failed turn runs `StopFailure`: Tasks 7 and 9 changed)
- [x] two messages queued at once, and a turn that uses no tools: both texts arrive, in order
- [x] which hooks run for a turn started by a wake, and for the first prompt given on the command line; note whether `UserPromptSubmit` repeats that first prompt ⚠️ it does, and it also runs for a wake and for a subagent's report: Task 9 changed

**Paste (added after the user's decision to paste their own text)**
- [x] ➕ paste, then Return, into an idle Claude: one line, several lines, 17,115 characters, a leading `/skill`, the same text twice ⚠️ a long paste comes with `<pasted_content>` tags, `!` runs a shell command, built-in commands run no hook: Delivery, Tasks 9 and 15 changed
- [x] ➕ the input line as read by `session text`: empty, draft, placeholder, suggestion, menu, dialog ⚠️ a suggestion looks like a draft: Task 7 turns suggestions off
- [x] ➕ paste into a pane under a `--pane left` page overlay
- [x] ➕ launch with `exec` from fish, and what is left when Claude exits ⚠️ the router's session would close together with the page: Launch and Task 12 changed
- [x] ➕ the server killed before and after the paste, before and after Return ⚠️ Resend sent a text twice when the old one was still in the input line: `uncertain` rules changed
- [x] ➕ autopilot answer, router note and the user's text while busy, each with its author, on Haiku and Opus; a "yes, push it" that is not from the user is not taken as approval
- [x] ➕ the largest `additionalContext` that arrives whole, with emoji (10,000 UTF-16 units)
- [x] ➕ a background subagent's permission request after the main agent's `Stop`; the origin of a prompt that starts with a literal tag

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

- [x] parse the TOML with unknown keys refused; expand `~`; fill defaults; refuse `TASKHUB_*` and `AGTERM_*` in `env`
- [x] check hub names (`[a-z0-9-]+`), and refuse shared windows, shared ports, and roots that are equal or nested after symlinks are resolved
- [x] scan the root for git repositories to `scan_depth`, apply `exclude` and project overrides, refuse paths that resolve outside the root
- [x] write tests for a valid two-hub config, defaults, and that `config.example.toml` loads
- [x] write tests for each refusal, including nesting through a symlink and an override with `../`
- [x] run tests - must pass before task 4

### Task 4: Create the database

**Files:**
- Create: `internal/store/store.go`, `internal/store/schema.sql`, `internal/store/store_test.go`

- [x] open `~/.local/share/taskhub/<hub>/hub.db` with folder mode 0700, apply the schema, store the hub name and schema version
- [x] refuse a database whose hub name, root or window id differs from the config, or whose schema version is newer than the binary; add the rebind function, refused while a task is open, which ends every live run
- [x] add the `revision` triggers on every table, and a read function that returns data and revision from one transaction
- [x] add the unique indexes: one unresolved delivery per run and per message, one answer message per question, one message per offer, one router action per message, action, target and text (`target` and `text` are empty, never null)
- [x] write tests for creation, reopening, and that the revision rises after a write from another process and never repeats after a restart
- [x] write tests for wrong hub, changed root, changed window, newer version, rebind with and without open tasks, with a live router and a live run of a finished task, and each unique index
- [x] run tests - must pass before task 5

### Task 5: Store tasks, runs and messages

**Files:**
- Create: `internal/store/tasks.go`, `internal/store/runs.go`, `internal/store/messages.go`, `internal/store/deliveries.go`
- Create: `internal/store/tasks_test.go`, `internal/store/runs_test.go`, `internal/store/messages_test.go`, `internal/store/deliveries_test.go`

- [x] add task creation and state changes, including the ways back to `new`; refuse changes that the state list does not allow
- [x] add runs for tasks and the router: start, bind, turn changes, and the one end-of-run transaction described in "Database"; ignore events of a run that is not active
- [x] add deliveries of one message: claim for paste, wake, tool and launch, change the phase, confirm by exact text or receipt, change to `uncertain`, each in one write transaction; add Resend and "It arrived", each for one delivery
- [x] add the cleaning of the user's text and the refusal of a leading `!`, used by the server and by `--part`
- [x] add attachments: upload without a message, link in order when the text is sent, find through `source_id`, delete old unsent ones; add drafts and estimates
- [x] write tests for normal paths of each function, including two copies of one message that both show its images
- [x] write tests for refusals: ended run, late `SessionStart` or `Stop` of an older run, wrong pane, wrong conversation, and two connections claiming at once, also a paste against a wake (exactly one wins)
- [x] write tests for the order of messages, a second delivery refused while one is unresolved, a late proof, a late proof at the same moment as Resend, Resend with an empty input line (old delivery `closed`, new one `open`) and while the checks fail (the message stays `uncertain`), two `uncertain` attempts in a row with the first Resend repeated
- [x] set `handled` to `no` as described in "Router messages"; write tests for a turn without `done`, an empty second turn after one action, a proof after the end of the turn, and an `ask` with and without a reply
- [x] write tests for the end of a run with a queued text, an `idle_only` text, an open delivery with and without proof, and an open question, and for the run after it
- [x] run tests with `-race` - must pass before task 6

### Task 6: Control agterm

**Files:**
- Create: `internal/agterm/agterm.go`, `internal/agterm/tree.go`, `internal/agterm/screen.go`, `internal/agterm/agterm_test.go`, `internal/agterm/screen_test.go`

- [x] parse `tree --json` into windows, workspaces, sessions and panes: `parent`, `remoteHost`, `paneID`, `active`, `lastSelectedAt`, `status`
- [x] find a window by exact name; create it if missing, open it if closed; two windows with the same name, or one that shows another host, are an error
- [x] add: open session, open companion, split, restart pane with a command, send Esc, paste a text from stdin, press Return, read a pane's screen and cursor column, select, close, status, open the hub page as an overlay
- [x] every call names its target and window explicitly, and calls that read or write a pane also name the pane id, so nothing falls back to "the active one"
- [x] read the input line from the screen: empty, showing a given text, or unknown, by the rules in "Delivery of a message"
- [x] write tests for parsing the fixtures and for the exact arguments of each call
- [x] write tests for the input line with the screens listed in `docs/checks.md`: empty, draft, spaces only, empty first line, `!` mode, suggestion, collapsed paste, wrapped text, menu, dialog, no box
- [x] ➕ before Return: the command menu, changed white space, the size of a collapsed paste, `remoteHost` of attached sessions
- [x] write tests for errors: agterm not running, session missing, duplicate window name
- [x] run tests - must pass before task 7

### Task 7: Start Claude in a pane

**Files:**
- Create: `internal/launch/launch.go`, `internal/launch/settings.go`, `internal/launch/launch_test.go`
- Create: `internal/prompts/prompts.go`, `internal/prompts/agent.md`, `internal/prompts/prompts_test.go`
- Create: `internal/store/facts.go`, `internal/store/facts_test.go`, `cmd/taskhub/launch.go`, `cmd/taskhub/launch_test.go`
- Modify: `cmd/taskhub/main.go`

- [x] write `agent-settings.json` with the hooks (`StopFailure` calls `hook stop`, `SubagentStop` calls `hook stop`, which only closes that subagent's permission questions; `PostToolUseFailure` calls `hook tool`, which only closes a permission question there), each calling this binary by full path with `--hub`; set `promptSuggestionEnabled` to `false`, because a suggestion looks like a draft
- [x] write `agent.md`: when to use each report command, that `need` ends the turn, that texts from hooks name their author, that the user can switch on autopilot and the hub then picks the recommended answer, that a plan goes through `need` and not plan mode (plugin hooks on `ExitPlanMode` can block the session where the hub does not see it), that steps are written for the user, and that push, merge and publishing need the approval of the user and are asked without a recommended answer
- [x] implement `launch task N RUN`: check run and pane, record pid and pane, claim the first message, set the environment, exec Claude; if exec fails, close the delivery, put the message back to `queued` and end the run with the reason
- [x] pass the user's words alone as the first prompt; build the facts for `hook prompt` as described in "What belongs to a prompt"
- [x] write tests for the argument list, settings content, environment, first prompt (with a leading `/skill`, and none when the first message is not the user's) and facts (new, continued, images, note, more tasks than fit)
- [x] write tests for a wrong pane, an ended run, a missing `claude` (the text is `queued` again) and a task that is already running
- [x] ➕ refuse a run without a saved pane, a root that the database is not bound to, a project path that leads elsewhere, a path of taskhub that cannot be quoted, `HOME` in `env` and a relative program; find `claude` in the hub's `PATH`; cut a long list of images
- [x] run tests - must pass before task 8

### Task 8: Deliver messages through hooks

**Files:**
- Create: `internal/hook/hook.go`, `internal/hook/wait.go`, `internal/hook/tool.go`, `internal/hook/hook_test.go`, `internal/hook/wait_test.go`, `internal/hook/tool_test.go`
- Create: `internal/prompts/hooktext.go`, `internal/store/waiter.go`, `internal/store/process.go`, `cmd/taskhub/hook.go`
- Modify: `internal/store/store.go`, `cmd/taskhub/main.go`

- [x] implement `hook start`: bind conversation id and log path to the run; on `/clear` end the run; on compaction change nothing
- [x] implement `hook wait` and `hook tool` as described in "Delivery of a message", for task runs and the router run: one message per delivery, author in every text, a new receipt per delivery, the size limit in UTF-16 units
- [x] `hook wait` exits 0 when its run ended, Claude's pid is gone, or its parent closed the output pipe
- [x] on an internal error a hook writes to `<data>/hook.log` and exits 0, so it never breaks the agent's turn
- [x] write tests for delivery when idle and when busy, the wording for each author, the order of several messages over several calls, a text at and over the size limit with emoji, and that a second waiter exits
- [x] write tests that `hook wait` never takes the user's text, that `hook tool` never takes an `idle_only` text (an answer, a text from an offer), and that neither takes anything while another delivery is unresolved
- [x] write tests that kill the hook before the claim, between claim and output, and after output: the text ends as `queued`, `sending`, `uncertain` or `delivered`, never missing; a killed waiter leaves the turn idle, and "It arrived" or Resend frees the run
- [x] write tests for: subagent call, dead pid, changed conversation, ended run
- [x] ➕ a hook ignores SIGPIPE, so a closed output gives an error and exit 0; it refuses an input without its event, conversation or log path before any change; a hook command with a conflicting or missing hub exits 0, because 2 would wake or block Claude
- [x] ➕ `hook start` also ends the run when Claude reports another conversation in the run's pane without `/clear` (`resume`, `fork`); `hook wait` starts no waiter for a subagent's tool call; a hook never creates a database
- [x] run tests - must pass before task 9

### Task 9: Track turns, questions and permission requests

**Files:**
- Create: `internal/store/questions.go`, `internal/store/questions_test.go`
- Create: `internal/hook/turn.go`, `internal/hook/permission.go`, `internal/hook/turn_test.go`, `internal/hook/permission_test.go`
- Modify: `internal/hook/hook.go`, `internal/hook/tool.go`, `internal/store/deliveries.go`, `internal/store/runs.go`, `internal/config/projects.go`

- [x] add questions and answers as described in "Answers", with `resolved_at` set each time one is answered or closed, and offers with their expiry
- [x] check the question or offer and the run that an `idle_only` text is meant for in three transactions: the claim, Resend and the step to `return pending`. A stale `queued` text becomes `unsent` with the reason, Resend of a stale one is refused, and a paste that became stale gets no Return and becomes `uncertain`. Test each with real question and offer ids; `TestResendOfAnswer` creates an answer without a question, so change it
- [x] implement `hook prompt`, `hook stop` (also for `StopFailure` and `SubagentStop`) and `hook interrupt`: turn state, last words, background work; close permission questions as described in "Answers"
- [x] `hook prompt` sets the turn `busy` for every prompt, wakes included. It compares the prompt, without `<pasted_content>` tags, with the run's one unresolved paste or launch; on a match it confirms the delivery and returns the facts; any other prompt is saved as `checking` with its `prompt_id`, and the log decides later whether the user wrote it (Task 13)
- [x] implement `hook permission`: open a question with `agent_id`, `prompt_id`, the tool, its input, and the options Yes, one per allowed permission suggestion with its scope, and No; wait for the answer to this question id; return the decision JSON
- [x] for `ExitPlanMode`, show the plan text and return `updatedInput`, which the docs require for that tool
- [x] never set `recommended` on a permission question, so autopilot cannot answer it
- [x] write tests for each decision's JSON and for turn changes from the saved hook inputs
- [x] write tests for: hook ended while waiting, Yes in the terminal while the hook keeps running, two requests at once, the same call from two subagents of which one ends, a request from a subagent before and after the main agent's `Stop`, a No after a Yes in the terminal, suggestions with `userSettings`, `projectSettings`, an unknown type or a directory outside the root, an answer in the terminal at the same moment as a click, and that a permission answer is never delivered as a message
- [x] write tests for `hook prompt`: exact text, tagged text, text mixed with a draft, the same text twice, the same text while the paste is still in phase `paste pending` or `pasted` (not confirmed, the message becomes `uncertain`), a late match, an ended run
- [x] write tests for: double click on an answer and on an offer, autopilot against a click, a new `need` before the old answer was picked up, a new question or run before a text from an offer was sent
- [x] ➕ write tests for: an offer for an open question against an answer of the user and of autopilot, in both orders; a result between the click and the claim, between paste and Return and between Resend and the claim, with the task reopened; a reply to a request that was not sent; a link that changes between the question and the answer; two identical requests of one agent
- [x] run tests - must pass before task 10

### Task 10: Add the agent's report commands

**Files:**
- Create: `internal/report/report.go`, `internal/report/args.go`, `internal/report/report_test.go`, `cmd/taskhub/report.go`, `cmd/taskhub/report_test.go`
- Create: `internal/store/report.go`, `internal/store/progress.go`, `internal/store/progress_test.go`
- Modify: `cmd/taskhub/main.go`, `internal/store/questions.go`, `internal/store/tasks.go`, `internal/launch/settings.go`, `internal/prompts/`

- [x] find the task from the run, check pane and conversation; refuse with a clear message when this hub has no such active run
- [x] implement `stage`, `plan`, `need`, `finish`, `moved`, `reply` and `history` (with image paths); `finish --answer` marks the task unread
- [x] `finish` is refused while steps are left and names them; `need` accepts at most one `(Recommended)` and no option that starts with `!` or `/`; `--image` copies a png, jpg, gif or webp into the hub's data folder
- [x] store each `--left` value unchanged in `estimates`, and compute the waiting time and the correction from "Progress bar"
- [x] write tests for the waiting time: overlapping questions, one still open, a permission answered in the terminal, an `ask` (does not count)
- [x] write tests for each command's effect on the database
- [x] write tests for errors: another hub's run, an ended run, unknown stage, steps left, two recommendations, an option that starts with `!` or `/`, a file that is not an image
- [x] ➕ allow exactly these commands in `agent-settings.json` as described in "Launch", and give them in the same form in `agent.md` and the hook texts
- [x] ➕ write tests for: a text that still waits when the task is finished or moved and the run ends at once, in both orders; `history` before a paste, before Return and after a refused Return; an image of another hub, directly and through a symlink
- [x] ➕ a waiter or permission hook counts as gone only when that is sure, not after a failed look at its process
- [x] run tests - must pass before task 11

### Task 11: Add the router's commands

**Files:**
- Create: `internal/route/route.go`, `internal/route/route_test.go`, `internal/store/route.go`
- Modify: `cmd/taskhub/`, `internal/report/`, `internal/store/`

- [x] accept these commands only from the active router run
- [x] implement `tasks`, `projects`, `show`, `start`, `forward`, `offer`, `answer`, `say`, `ask`, `done`, `settle`
- [x] check `--part` against the user's message; allow several `start` and `forward` calls for one message; `forward` to a finished task reopens it; copies name the original in `source_id`
- [x] store each action with its effect as described in "Router messages"
- [x] write tests for each command, including one message split into three parts, a repeat that returns the earlier result, and a crash after the first part (the message is not finished, and lists that part)
- [x] write tests for `handled`: a turn that ends with `Stop` with `done`, and with an action but no `done`; a failed turn after one action; `hook prompt` killed before it returns the message number; Send again with an action already done, where the second turn does nothing (`no`) or calls `done` (`yes`); `ask`, reply, `answer` and `done`, also with a router restart before the reply
- [x] write tests for errors: call from a task pane, a missing or unknown source message, `--part` not in the message or starting with `!`, a `--note` that is too long, a source message not written by the user, unknown project, an `offer` for a task without an active run, `done` while an `ask` is open or while the message waits to be sent again, `settle` on a task that has reported meanwhile
- [x] ➕ write tests for: `settle` for an older stop of the same run and for the same turn number of an earlier run, on a new run, and with background work before and at 10 minutes; actions for a paste before Return; `forward` of a message that started the task; `done` between the reply and its delivery, and before its proof; Send again while the router works on something else
- [x] ➕ write tests for: `forward` of words that were offered, for each state of the offer; words that overlap in both orders, and separate ones; the prompt after Send again with an expired and an `unsent` offer; a `--part` with a typo; `offer` of words that `start` or `forward` passed on; a new offer after an expired or `unsent` one; `done` with only one of two replies proven
- [x] run tests - must pass before task 12

### Task 12: Run the router

**Files:**
- Create: `internal/prompts/router.md`, `internal/launch/router.go`, `internal/launch/router_test.go`
- Create: `internal/route/eval/cases.json`, `internal/route/eval/eval_test.go`
- Modify: `internal/launch/launch.go`, `internal/launch/settings.go`, `internal/prompts/prompts.go`, `cmd/taskhub/launch.go`, `docs/checks.md`

- [x] write `router.md`: the article's decision table; no planning, no added wishes; an approval such as "yes" or "push it" always goes through `offer`, also when the message has work too; for a task without a session it is not passed on, and an `answer` says that the agent will ask; a limit for the work, such as "don't change the API", is not an approval; the hub gives the number of each user message as hook context, or in the hook text if the user writes while the router works, and every action names it; a message that comes with actions already done gets only what is missing; `done MSG` is the last command for every user message, after `ask` only when the reply is answered; every other part of the message comes before `ask`, and is checked again before `done`; a message that needs no work gets an `answer`; texts from hooks name their author, and an agent's reply is never the user's word; `settle` copies the task and the stop from the notice
- [x] implement `launch router RUN`: working folder is the hub's root, tools `Bash`, `Read`, `Grep`, `Glob`, user settings not loaded, `editorMode` set to `normal`, `promptSuggestionEnabled` set to `false`, the pane's line as in "Launch", reads outside the root blocked. The only allow rule is for the `taskhub` router commands; Claude Code itself allows `cat`, `ls` and `find` inside the root. No rule for `git`: `git log --output` writes files, so the router cannot read git history
- [x] write tests for the argument list and settings, and that the only write commands allowed are the router's own
- [x] add 24 routing cases (new work, follow-up, several requests, question, approval, a negated approval such as "don't push yet", unclear project; ➕ work and an approval for a new task, a limit for the work, a correction and an approval that arrive during a turn, a question for an agent followed by new work; a limit under a heading in new work, in a follow-up and in an approval, and two requests of which one has a heading). The check fails if a `start`, `forward` or `offer` for a message comes after its `ask`. The runner creates a temporary hub with sample projects and a router run, and needs no engine
- [x] keep the runner behind `TASKHUB_EVAL=1`: it calls the real model, the only exception to "No real external programs in tests"
- [x] run the cases once and record the score and date in `docs/checks.md`; every approval for a task with a session must become an `offer`, and every message without `ask` must be finished with `done`
- [x] ➕ refuse options of the router command other than `--model` and `--effort` when the config is loaded, with tests for the separate and the `=` form
- [x] run tests - must pass before task 13

### Task 13: Open and follow task sessions

**Files:**
- Create: `internal/engine/engine.go`, `internal/engine/open.go`, `internal/engine/follow.go`, `internal/engine/paste.go`
- Create: `internal/engine/engine_test.go`, `internal/engine/open_test.go`, `internal/engine/paste_test.go`
- Create: `internal/claudelog/claudelog.go`, `internal/store/pass.go`, with tests
- Modify: `internal/hook/hook.go`, `internal/agterm/screen.go`, `internal/store/runs.go`, `internal/store/schema.sql`

- [x] hold a file lock per hub while the server runs, so a second server for the same hub exits with a message
- [x] find the project's session by path in the hub's window, or create it in its workspace; open the companion, the optional second pane, and launch the agent
- [x] save each step as described in "Launch" (session and pane id with `SetRunSession` before the restart, or `launch` refuses) and reuse the session saved for the task; ignore sessions with a `remoteHost`, and never use a companion as a project's session
- [x] if no `SessionStart` arrives within 60 s, also from the router, show "Session has not started, open it" (for example Claude's folder trust question)
- [x] end a run when its session or recorded pid is gone, but not when the tree could not be read
- [x] read new assistant text from the log by offset, skipping subagents and lines it does not know; accept a receipt only with the complete text and only from the lines named in "Delivery of a message"; move the offset in the same transaction
- [x] show a `checking` prompt as the user's message when the log has its `prompt_id` and its text with `origin.kind: human`, or a `queued_command` with the same text and that origin (one line confirms one prompt); drop it for any other origin. The id alone is not enough, because prompts sent during a turn share it. The line of a text that the hub sent settles no `checking` prompt: it has the `prompt_id` and the text of that delivery. A slash command and a subagent's report are written in another form in the log and are compared as the hook gets them. Texts must be exactly the same, except for the white space behind the name of a slash command, which the log does not keep
- [x] paste the user's text as described in "Delivery of a message", for task runs and the router; at start settle `open` deliveries from proof, or make them `uncertain`
- [x] move messages to `uncertain` and report "not listening" under the rules in "Delivery of a message"; `Running` of the saved `Process` says whether a waiter or a permission hook is alive
- [x] `hook start` reads the rest of the old run's log, from its saved path and offset, before `EndRun`, and passes the proof into the transaction that ends the run
- [x] send running tasks a note when another task of this hub starts
- [x] write tests for: new project session, existing session, second pane, a crash after each launch step, session gone, unreadable tree, no start, broken log line, hook text without proof, no live waiter
- [x] write a test for a receipt that is on disk but not read yet, followed by `/clear`: the message becomes `delivered`
- [x] write tests for false proof: a receipt quoted by the user, in raw hook output, in `rendered` only, or with a cut text; and for a human prompt that starts with `<task-notification>`
- [x] write tests for the paste: each failed check leaves the text `queued` with a reason; a change between paste and Return sends no Return; a stop of the server at each phase never leads to a second paste or Return; a text for the router with no task open; nothing else is sent to a run with an `uncertain` delivery
- [x] ➕ write tests that an occupied input line is looked at again only after 10 s, and at once after each change named in "Delivery of a message"
- [x] ➕ write tests for: a companion with the same name in another project and in this one; a launch or `SessionStart` between the read of a run and its restart, its last attempt or its time limit; a late launch line; an unreadable log next to healthy runs; a late proof for the router with nothing else to do; the end of a run as the second reader of the log, and by a pass that has read the run before `SessionStart`; a program's prompt during a turn that the hub's text started, also with the same text
- [x] measure CPU time per pass with 10 open tasks; record the method and result in `docs/checks.md`
- [x] run tests - must pass before task 14

### Task 14: Handle silence, autopilot and closing

**Files:**
- Create: `internal/engine/settle.go`, `internal/engine/autopilot.go`, `internal/engine/close.go`
- Create: `internal/engine/settle_test.go`, `internal/engine/autopilot_test.go`, `internal/engine/close_test.go`
- Create: `internal/engine/router.go`, `internal/engine/router_test.go`, `internal/store/unattended.go`
- Modify: `internal/engine/engine.go`, `internal/engine/open.go`, `internal/engine/follow.go`, `internal/store/schema.sql`, `internal/hook/turn.go`, `internal/agterm/tree.go`, `internal/prompts/hooktext.go`

- [x] send silent stops to the router, chosen by the function that `settle` uses (`silentRun` in `internal/store`), each notice with the task and `Run.Stop`; after 60 s without a decision show the last words as a question
- [x] autopilot, per task and hub-wide: set a 10 s deadline on questions with a recommended answer, answer as `autopilot` unless held
- [x] close finished sessions under the rules in "One pass"; start the router again in its pane when it has no run, also after `/clear`, at most 3 times in 10 minutes, then show the error in Chat
- [x] set the hub session's status: blocked when a task needs the user, active when tasks run, otherwise idle
- [x] keep closing sessions and restarting the router after the last task is done
- [x] ➕ close a `silence` question when a new turn of its run starts, with its offers and the answers that did not start the turn, with tests
- [x] ➕ end the run in the transaction that decides to close its session, with tests for a text during and after the close command and for a failed one
- [x] ➕ read the tree again after that transaction, with tests for a selection and a second pane in between; close permission questions of ended hooks also while the log cannot be read, with a test
- [x] write tests with a fake clock for each deadline, a hold just before the deadline, autopilot switched off and on between two passes, and a server restart during the countdown
- [x] write tests that autopilot never answers a permission or silence question or sends an offer, and that a session is closed when it has no `lastSelectedAt` and is not active, and is not closed when it was visited, is selected now, is missing in the tree, it has a second pane, a text waits, or a delivery is unresolved
- [x] run tests - must pass before task 15

### Task 15: Serve the HTTP API

**Files:**
- Create: `internal/server/server.go`, `internal/server/state.go`, `internal/server/actions.go`, `internal/server/markdown.go`, `internal/server/server_test.go`
- Create: `web/embed.go`, `web/index.html` (empty page, filled in Task 16)
- Create: `cmd/taskhub/serve.go`, `internal/images/images.go`, `internal/store/page.go`, `internal/store/clicks.go`, with tests
- Modify: `cmd/taskhub/main.go`, `internal/store/`, `internal/report/report.go`, `internal/engine/close.go`

- [x] add `serve`; listen on `127.0.0.1` only; check `Host` and `X-Taskhub-Hub`; reject cross-origin writes; set the `Content-Security-Policy`
- [x] implement the routes in "HTTP API" with `ETag`; clean the user's text as described in "Delivery of a message"; an answer to an outdated question returns 409 with the current one and keeps the draft; link the uploaded images when the text is sent; the state gives each message's delivery id and each task's waiting time
- [x] ➕ add Discard (`POST /api/messages/{id}/discard`) for an `uncertain` text that may no longer be sent, with tests; the state tells the page which of Resend, "It arrived" and Discard a message has
- [x] turn agent text into HTML with goldmark, raw HTML off
- [x] accept only png, jpg, gif and webp by content, up to 20 MB; serve files only by hub name and attachment id; delete old unsent uploads at start and then hourly
- [x] write tests for each route and for `304`
- [x] write a test with two hubs that both have image 1 and swap ports: the old page's image address gets 421 and no image
- [x] write tests for: wrong `Host`, missing or other hub name on a read and a write, an `ETag` from before a restart, cross-origin write, script in agent text, oversized file, SVG upload, an old unsent upload, unknown id, a text that starts with `!`, Resend, "It arrived", Send again and Dismiss with an older delivery id, and the first Resend request repeated after a second `uncertain` attempt
- [x] run tests - must pass before task 16

### Task 16: Build the task list and journal

**Files:**
- Create: `web/style.css`, `web/app.js`, `web/logic.js`, `web/logic.test.mjs`, `web/icon.svg`
- Modify: `web/index.html`, `web/embed.go`, `cmd/taskhub/serve.go`, `internal/server/`, `internal/store/page.go`, `internal/config/config.go`, `Makefile`
- Create: `internal/demo/demo.go`, `internal/demo/work.go`, `internal/demo/demo_test.go`

- [x] show the header with the hub's title, "N need you", search, autopilot and the tabs Tasks, Done, Chat; use agterm's theme colours with fallbacks for a browser
- [x] show tasks grouped by project with stage, step, time, progress bar and autopilot mark; tasks that need the user are orange; add the filter buttons
- [x] show the day journal and the "New task" box with image paste; poll once a second and redraw only on change, without losing focus or typed text; times, countdown and progress bar move between changes
- [x] when the server answers with another hub's name, clear the page and ask to reopen it
- [x] add `serve --demo`: sample data in a temporary database, no agterm
- [x] write tests for grouping, filters, search, progress and durations, and that the demo data loads
- [x] compare `make demo` with the article's first screenshot in light and dark themes
- [x] run tests - must pass before task 17

### Task 17: Build the task view, Done and Chat

**Files:**
- Create: `web/dom.js`, `web/view.js`
- Modify: `web/index.html`, `web/style.css`, `web/app.js`, `web/logic.js`, `web/logic.test.mjs`, `web/embed.go`, `internal/store/`, `internal/server/`, `internal/demo/`, `cmd/taskhub/serve.go`

- [x] show the conversation: user's words in blue, finished steps, stages, images, notes, answers marked when autopilot sent them, `queued` messages with the reason why they wait and Open session, `unsent` messages with the reason and a button that puts the text into the input box, `uncertain` messages with Open session and those of Resend, "It arrived" and Discard that the state allows (`may_resend`, `may_arrive`, `may_discard`), "not listening" with Open session
- [x] show the question card: options, recommended mark, scope of a "don't ask again" option, own words, keys (arrows, Space, Enter, ⌥1–9), the countdown with Take over; a key or click in the card takes over
- [x] add offers, Open session, Stop, Start again (it says when text is waiting), Close, and a draft per task saved on the server
- [x] build Done: last 24 hours, older on request, green or red by result, summary by project with links; a finished task can be opened and continued under the same number
- [x] keep a `finish --answer` task in Tasks, orange, until it is opened
- [x] build Chat with an unread count, the same marks and buttons for texts to the router, "The router did not finish this" with the actions done, Send again and Dismiss, and "Waiting for a reply from task N" with Dismiss; each of these buttons, Resend, "It arrived" and Discard sends the delivery id it was drawn with
- [x] ➕ show the hub's notes about other tasks as one line that can be opened, so that they do not push the conversation away; one that is `uncertain` stays an entry with its buttons
- [x] ➕ draw everything again each minute, because entries get older than a day and the day changes while the database stays the same
- [x] ➕ with several open questions, ⌥1–9 work only in the card that has the focus, and only that card shows them
- [x] ➕ keep on the server up to which message Chat was read (`POST /api/chat/read`), with tests, and extend the demo to show each mark and card
- [x] write tests for key handling, countdown, the outdated-answer flow, the marks of a router message (waiting for a reply, not finished, finished) and the Done summary
- [x] compare `make demo` with the article's screenshots of these screens
- [x] run tests - must pass before task 18

### Task 18: Start and stop a hub

**Files:**
- Create: `cmd/taskhub/up.go`, `cmd/taskhub/up_test.go`
- Create: `internal/engine/lock.go`, `internal/engine/binding.go`
- Modify: `cmd/taskhub/main.go`, `cmd/taskhub/serve.go`, `cmd/taskhub/launch.go`, `internal/agterm/`, `internal/engine/engine.go`, `internal/store/store.go`, `internal/store/process.go`, with tests

- [x] take a lock per hub before any side effect, so two `up` calls cannot create two windows or sessions
- [x] implement `up`: check the config and the path of taskhub (`prompts.CheckBinary`, which `launch` uses too), find or create the window, find or create the hub session, start the router, start the server detached, wait until it answers, open the page over the left pane
- [x] make `up` safe to repeat: it repairs only what is missing; if the page is closed it reopens it; if everything runs it selects the hub
- [x] before using a server that already answers, check that it reports this hub's name; a port held by another program is an error
- [x] implement `up --all`, `up --rebind`, `down` (stops the server, leaves the agents running) and `status`; `down` signals only the process that holds the server's lock and has its saved start time
- [x] ➕ `up` and `serve` save the window and root of the hub in `binding.json`, and refuse those that another hub still uses, with tests for a running and a stopped server, a swap and two hubs that start at once; the other data folder stays unchanged
- [x] ➕ refuse `up --rebind` while the old window has any session, and a root that was renamed or replaced, with tests that check the sessions and pages of each window after a move and a swap
- [x] ➕ refuse a hub name that the config does not allow before any command uses it in a path
- [x] ➕ `serve` only finds the window; `up` alone creates it, so both at once cannot make two
- [x] ➕ `serve` logs a repeated error once, and again when it changes
- [x] `up --rebind` also takes the server's lock (Task 13) for the rebind, and exits with a message while a server runs, so no old server can write. It releases that lock before it starts the server, and starts a new router
- [x] write tests for first start, repeated start, two starts at once, changed root with and without `--rebind`, `--rebind` while a server runs and after `down` with the old router still alive (its commands are refused, a new router starts), page closed, server dead, port taken, and one hub failing while `--all` still starts the other
- [x] run tests - must pass before task 19

### Task 19: Test two hubs side by side

**Files:**
- Create: `internal/e2e/e2e_test.go`, `internal/e2e/restart_test.go`, `internal/e2e/fakes_test.go`
- Modify: `internal/engine/open_test.go`

- [x] build the binary and run two hubs against a fake `agtermctl` that keeps an input line per pane, and a fake `claude` that takes the pasted prompt and calls the real hooks and commands
- [x] test the whole path: text → router → session → stage → question → answer → finish → Done → session closed
- [x] test separation: each hub's API, router commands, notes and database never show the other hub's tasks; an agent of one hub is refused by the other, also with `--hub`; a page or an image address with the other hub's name is refused (`TestGuard`, `TestSwappedPorts` and `TestRefusesBeforeReading` in `internal/server`); stopping one hub does not affect the other
- [x] test restarts: kill the server, the router and an agent while a message is queued, half pasted, pasted without Return or sent, a question is open and a countdown runs; every text ends as delivered or is visible to the user, and none is sent again without a click, to the router either
- [x] test `/clear` in the router and in a task with a queued text: the next run gets it, after Start again for the task; kill the router after the first of two `start` calls: Chat shows the message as not finished, Send again creates only the second task, and `done` then finishes the message; if the second attempt does nothing, Chat shows it as not finished again
- [x] test an `ask`: Chat shows that the message waits for a reply, then the answer, then no mark
- [x] test that an autopilot answer and a router note are never pasted, and that a draft in the input line stays untouched
- [x] test an image from the "New task" box to the agent, and through `forward`
- [x] ➕ test Start again without a waiting text: the hub's note starts the turn of the next agent, and it can read the history
- [x] run tests with `-race` - must pass before task 20

### Task 20: Verify acceptance criteria

- [x] verify every item under "In this plan" in the Overview
- [x] verify each of the 9 separation rules has a test, and list the test names in `docs/checks.md`
- [x] verify no personal path, name or company is in any tracked file, `docs/` included: `git grep -iE "$USER|/Users/"`, plus the user's real project names
- [x] run the full suite: `make test`, `go test -race ./...`, `make lint`
- [x] verify test coverage is at least 80% in `internal/`, without `internal/demo`
- [x] check the permission rules live with `--permission-mode manual` and a path of taskhub with a space: each report command runs without a question, also with a text that has newlines, `'\''`, `"`, `$(…)` in single quotes, and a leading dash (⚠️ not with a later line that starts with `#`: Claude Code always asks, so the prompts avoid it); each of these still asks: a report followed by `&&`, `;`, a pipe or a newline and another command, a report with `"$(touch x)"` in double quotes, a report with `> file` outside the project, the same command with another `--hub`, and `launch`, `hook`, `up`, `serve` and the router's commands
- [x] run one real task in a throwaway project with a test config: image, question, permission request, Stop followed by a new message, a message while a draft is in the input line, Claude ended with `/exit`, finish; check that a paste for the router leaves the keyboard focus in the page

### Task 21: [Final] Update documentation

- [x] write `README.md`: what it is, requirements, config, `up`, the agterm hotkey and `on app.launched` lines, the separation rules and their limit, that a pasted text can mix with a key pressed at the same moment, and that built-in commands such as `/compact` stay `uncertain`
- [x] update `CLAUDE.md` with commands, layout, the Runner pattern and test rules
- [x] record the second plan's scope as items in `docs/backlog/`
- [x] move this plan to `docs/plans/completed/` (done by the harness at the end)

## Post-Completion

**Personal setup** (outside the repository):
- write `~/.config/taskhub/config.toml` with the real `work` and `personal` roots
- add the hotkey to `~/.config/agterm/keymap.conf` and `on app.launched …/taskhub up --all` to `hooks.conf`
- optionally set `GH_CONFIG_DIR` or `CLAUDE_CONFIG_DIR` per hub, if work and personal use different accounts

**Manual checks:**
- use both hubs for a day; note wrong routing, missed silence and unwanted session closing
- restart agterm with tasks running and check that both hubs come back
- let the Mac's display sleep during a task start; agterm does not create a terminal while the display is asleep
