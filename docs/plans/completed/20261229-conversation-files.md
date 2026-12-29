# Open files from a conversation

## Overview

An agent often names a file, such as `internal/server/state.go:42`. Today that is only text. With this change the user clicks the name and reads the file in a panel over the hub's page.

- **Source:** backlog item `docs/backlog/files-from-a-conversation.md`.

**What the user sees**

- The name of a file that exists looks like a link, in replies, questions, results and Chat.
- A click opens the file in an agterm panel over the page, at 95% of its size: markdown rendered, code with colours, pictures and PDFs in a viewer. With a line number, the file opens at that line.
- The panel only shows the file. Closing it leaves the page as it was.

**Not in this plan**

- Names in plain text without backticks or a link. Plain text has many words that only look like a path, such as `j/k`.
- Folders, and files outside the hub's root, such as `~/.config` or an agent's temporary folder.
- Files named inside a document to review.
- Reading a file on a phone: the panel opens in agterm on the Mac.

## Context (from discovery)

- `internal/server/markdown.go` turns the texts of agents and the router into HTML. Of a link that is not a web or mail address, only its text stays.
- `config.Hub.Resolve` already follows symlinks and refuses a path outside the root or with `..`.
- `store.LastSession(ctx, 0)` gives the hub's session, whose left pane the page covers.
- **Checked with agterm 0.49.1 on 2026-12-29**, in a minimized window of its own:

| Step | Observed |
|---|---|
| `overlay open --text FILE --line 42 --size-percent 90` on a session with a page over its left pane | Opens; the page below stays |
| The same with `--markdown FILE --navigation` | Opens |
| Open a second file while one is open | Refused: `overlay already open` |
| `overlay close` | Closes the file; the page stays |
| `--text` with a program file, or a missing file | Refused |

- Not checked: how the panel looks, and which keys close it.

## Decisions

- **agterm shows the file, not the page.** This is what the backlog item says. agterm already has colours, line numbers, pictures and PDFs, and the contents of files do not go through the hub's HTTP server.
- **Only names in backticks and links count, and only if the file exists.** So a click seldom leads nowhere. The server checks this when it makes the HTML, and again at the click.
- **A relative name belongs to the task's project folder.** In Chat, a text without a task uses the hub's root.
- **A worktree needs the full path.** The hub does not know in which worktree an agent works, and the project folder can hold another version of the same file. `agent.md` will tell agents to link such a file with its full path: `[state.go](/full/path/state.go)`. If an agent forgets this, the click opens the version of the project folder.
- **A second file does not replace the first.** The page says that a file is already open. The hub does not close a panel that it may not have opened.

## Technical Details

- Forms: `path`, `path:42`, `path:42:7`, `path:42-50`, `path#L42`, relative or absolute. A file whose real name ends this way comes first.
- HTML: `<button type="button" class="file" data-do="file" data-path="ABSOLUTE PATH" data-line="42">` around the text or the code. Other links stay as they are.
- `POST /api/files/open` with `{"path": "...", "line": 42}`. The server resolves the path again inside the root and needs a regular file. 404 if it is gone or outside, 409 if a file is already open, 502 if agterm fails.
- The kind comes from the name: `.md` and `.markdown` `--markdown --navigation`, without the line; `.png`, `.jpg`, `.jpeg`, `.gif`, `.webp` `--image`; `.pdf` `--pdf`; all others `--text` with `--line`. ⚠️ `--text` refuses markdown and some other names, see `docs/checks.md`; then 415.

## Implementation Steps

### Task 1: Find file names in the texts of agents

**Files:** `internal/server/markdown.go`, `internal/server/state.go`, a new `internal/server/files.go`, tests

- [x] split a name into path and line, and resolve it in the root
- [x] give `toHTML` the folder of the text, and make buttons from code and links that name a file
- [x] tests: each form, a missing file, a folder, `..`, a symlink out of the root, a name with HTML characters, a web link as before
- [x] `make test` and `make lint` pass

### Task 2: Open the file in agterm

**Files:** `internal/agterm/agterm.go`, `internal/server/files.go`, `internal/server/server.go`, tests

- [x] `Window.OpenFile` with the exact arguments for each kind
- [x] the route, with the check of the path and the answers above
- [x] tests: arguments, a path outside the root, a file deleted after the page was drawn, a panel already open, no hub session
- [x] `make test` and `make lint` pass

### Task 3: Page and agents

**Files:** `web/app.js`, `web/style.css`, `internal/prompts/agent.md`, `internal/prompts/router.md`, tests

- [x] the click, the look of a file name, and the refusal shown like other failures
- [x] tell agents and the router to put file names in backticks, and to link a file in a worktree with its full path
- [x] ⚠️ no file name in the demo: it reads no files, and only names of files that exist become links
- [x] `make test` and `make lint` pass

### Task 4: Check and document

- [x] try it with the real agterm in a minimized window: code with a line, markdown, picture, PDF, second file; write the results in `docs/checks.md`
- [x] describe it in `README.md`, delete the backlog item, move this plan to `completed/`

## Risk

Other tasks change `web/app.js`, `web/style.css` and `internal/server` in worktrees of their own at the same time. This work is in the worktree `conversation-files`, and its changes there are small, but merging can need manual fixes.
