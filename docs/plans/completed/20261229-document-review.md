# Review documents in the hub

## Overview

An agent can show a plan, a draft or a diff in the hub. The user reads it over the hub's page, writes notes on a paragraph or a line, and the agent gets all notes at once with their line numbers.

- **Problem:** `taskhub need` has only a short question and images. For a document the user must open the session.
- **Solution:** a new agent command, `taskhub review FILE 'question' ['answer' ...]`. It is a question with a document. Everything that works for a question works here too: "needs you", autopilot, delivery, restart of the server or the agent.
- **Source:** backlog item `docs/backlog/document-review-in-the-hub.md`, from the article's section on decisions in context.

**Not in this plan**
- Showing a webrev page that is open in the session. The user chose the hub's own command. A test on 2026-12-29 showed that it is possible later: `agtermctl tree --json` lists the page, and `session overlay submit --value` gave the notes to the waiting webrev.
- Questions of the agent at a certain place of the document (the article has them).
- Syntax colours, a table of contents, and line numbers of the changed file for a diff.

## Context (from discovery)

- **Commands of the agent:** `internal/report/report.go` (`need`, `copyImage`, `inOtherHub`), allowed without a question by `reportRules` in `internal/launch/settings.go`, explained in `internal/prompts/agent.md`.
- **Questions:** `internal/store/questions.go`. `addQuestion` closes the older question, `answer` saves the answer and queues the message in one transaction. Autopilot answers only a `need` with a recommended answer that is not `held`.
- **Database:** the task "PR follow-up mode in the hub" adds version 2 (`internal/store/pulls.sql`, `upgrade` in `store.go`).
- **Order:** this plan builds on that work, which is committed on this branch. It uses version 3, and version 4 since the hub merges the notes of several pages.
- **Markdown:** `internal/server/markdown.go` (goldmark, no raw HTML, safe links).
- **Page:** `web/view.js` (`questionCard`, `entryLine`), `web/app.js` (`actions`, `takeOver`, box submit), `web/logic.js` (`drafts` saves unsent text on the server and keeps a copy in the page).
- **Checked with goldmark 1.8.8 on 2026-12-29:**
  - Paragraphs and headings have source lines, and their `data-*` attributes are rendered.
  - The text of an item in an ordinary list has lines, but no HTML element of its own. `<li>` renders attributes, but has no lines. So `<li>` gets the lines of its text.
  - A table row has no lines. They come from its cells.
  - A ruler has only a position (`Pos`).
  - A code block does not render attributes. It needs its own renderer.

## Development Approach

- **testing approach**: Regular (code first, then tests in the same task), as in the first plan
- complete each task fully before moving to the next
- make small, focused changes
- **CRITICAL: every task MUST include new/updated tests** for code changes in that task, for success and error cases
- **CRITICAL: all tests must pass before starting next task**
- **CRITICAL: update this plan file when scope changes during implementation**
- run `make test` and `make lint` after each change

## Testing Strategy

- **Unit tests**: required for every task. Real SQLite file in `t.TempDir()`, `httptest` for the server.
- **Page logic** goes into `web/logic.js` and is tested with `node --test`.
- **Page look**: `make demo` shows a task with a document.
- **Whole path**: `internal/e2e` with the fake agterm and the fake Claude.

## Progress Tracking

- mark completed items with `[x]` immediately when done
- add newly discovered tasks with ➕ prefix
- document issues/blockers with ⚠️ prefix
- update plan if implementation deviates from original scope

## Solution Overview

```
agent: taskhub review plan.md 'Is this plan right?' 'Approve'
   -> copy of the file + question in hub.db -> the agent ends its turn
user:  card "Needs your review" -> Open document -> notes -> Send
   -> one message: answer + notes with lines -> paste or wake, as for any answer
```

Decisions:

- **The question keeps the source `need`.** The rules for closing, replacing and autopilot stay as they are. A second table holds the document.
- **The hub saves a copy.** The agent or another task can change or delete the file while the user reads.
- **Notes go with every answer of the user**: from an option, the box, the document, or an approval from Chat that the user sends with a click (an offer). Otherwise saved notes could be left behind without a word.
- **The answer reads the notes from the database**, in its own transaction. The request does not carry them: a page that was loaded again, or a second one, may not have them and would erase them.
- **The hub merges the notes of several pages.** The document can be open in two pages, and a page repeats a save whose answer was lost. If each save replaced all notes, one page would erase the notes of the other. So a page also sends the notes that it started from, and the hub adds only what the user changed there. If both pages changed the same note, it gets both texts. After an answer of the user, late changes come back without what that answer has sent.
- **A saved note keeps the question for the user** (`held`), so autopilot cannot answer while notes wait.
- **The server writes the text of the notes**, so that the answer and its notes are saved in one transaction.
- **Each note quotes the first line it belongs to**, at most 200 characters of it: a file can be one very long line. With it the agent finds the place in a diff, or in a file that has changed since.

## Technical Details

### Command

`review FILE 'question' ['answer' ...]`

- Answers follow the rules of `need`: `(Recommended)` at most once, none starts with `!` or `/`.
- The file must be a regular file in UTF-8 without NUL, not empty, at most 512 KB, and not in the data folder of another hub (also behind a symlink). 512 KB is an estimate, not a measured limit.
- Kind by name: `.md` and `.markdown` are `markdown`, `.diff` and `.patch` are `diff`, all others `text`.
- The name for the user and for the notes is the path relative to the task's project, or the absolute path outside it.

### Database, versions 3 and 4

```sql
CREATE TABLE documents (
    question_id INTEGER PRIMARY KEY REFERENCES questions (id),
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('markdown', 'diff', 'text')),
    body        TEXT NOT NULL,
    notes       TEXT NOT NULL DEFAULT '[]' -- JSON: [{"from":12,"to":15,"text":"..."}], from 0 is a note on the whole file
) STRICT;
```

- The table is in a new file `internal/store/documents.sql`, as `pulls.sql` is for version 2.
- Version 4 adds the table `note_saves` in `internal/store/note_saves.sql`: the number and the notes of the last save of each page for a document. With it the hub knows which saves have arrived.
- `upgrade` runs each missing step in order, in its one write transaction: 1 to 2 adds the pull requests, 2 to 3 the documents, 3 to 4 the saves of notes. Each step creates the revision triggers only for its own table.
- A server of the old version that still runs keeps working, because no old table changes.

### Text for the agent

```
Approve

Notes on docs/plan.md:

## whole file
Split this into two plans.

## lines 12-15
> The first line of this paragraph
This contradicts task 3.
```

- The first part is the picked answer or the user's own words. It is missing if the user sent only notes.
- Notes are in the order of the file, the one on the whole file first.

### HTTP API

| Route | Use |
|---|---|
| `GET /api/documents/{question}` | name, kind, HTML, notes, `notes_text` (as the agent would get them), whether the question is open |
| `POST /api/documents/{question}/notes` | save the changes of a page and return all notes. The request has `page` (random), `number` (of the save), `seen` (the last save whose answer the page got), `was` (the notes that it started from) and `notes`; incomplete ones get 400. If the question is over: 200 if nothing would change, else 409 with the `notes_text` of what the agent did not get, which is all merged notes, or after an answer of the user only what is new |
| `POST /api/questions/{id}/answer` | no new field; `text` may be empty only if notes are saved |

- `/api/state` and `/api/tasks/{id}` give only the name and the number of notes, never the document: the page asks for them each second.
- The server checks each note: 1 ≤ `from` ≤ `to` ≤ number of lines, or both 0; the text is not empty; one note per range.

### HTML of a document

- Each block that can have a note has `data-from` and `data-to`. `diff` and `text` have one element per line; `diff` also a class for added, removed and header lines.
- Unlike the texts of agents, a line break in a paragraph does not become `<br>`: files are often wrapped at a fixed width.
- Front matter between `---` lines is shown as code.
- The page's `Content-Security-Policy` stays as it is: no inline style or script.

### Page

- The card is called "Needs your review" and has the button "Open document", with the number of notes.
- The document covers the list and the right side. At the top: name, question, number of notes, "Send notes", "Back to the task" (also Esc).
- A click opens a text field below the innermost block under the pointer. ⌘↵ or Save saves, Esc closes the field and keeps the saved note.
- "Send notes" is active only with notes. To approve without notes the user picks an answer in the card.
- Notes are saved like drafts: on the server and in the page until the server has them. Back to the task and a reload keep them.
- An answer goes only after the notes are saved. If saving fails, the page says so and sends nothing.
- While the document is open, the keys of the task behind it do nothing: ⌥1–9 and Enter cannot pick or send an answer that the user does not see, and Esc closes only the document.
- If the question is over while the document is open, the page says so, and "Put the notes into the text box" keeps them for the user to send.
- In the conversation, the entry of an old review still opens its document, without editing. If the question closed without an answer, the entry says how many saved notes were not sent with one.

## What Goes Where

- **Implementation Steps**: code, tests and documentation in this repository
- **Post-Completion**: the check with real daily work

## Implementation Steps

### Task 1: Save documents and upgrade the database

**Files:**
- Modify: `internal/store/store.go`, `internal/store/questions.go`
- Create: `internal/store/documents.sql`, `internal/store/documents.go`, `internal/store/documents_test.go`
- Modify: `internal/store/store_test.go`, `internal/store/pulls_test.go` (its upgrade test moved to `store_test.go`)

- [x] add `documents.sql` and set `schemaVersion` to 3; a new database gets the table too
- [x] let `upgrade` go step by step from the saved version, so that versions 1 and 2 both end as version 3
- [x] add `Question.Document`, saved by `OpenQuestion` in the same transaction as the question
- [x] add `Store.Document` and `Store.SaveNotes`; `SaveNotes` checks the notes, refuses a closed question, and sets `held` if there is at least one note
- [x] write tests for the upgrade: files of version 1 and of version 2 keep their tasks, questions and pull requests, two processes at once, a newer version is still refused, a change of `documents` raises the revision
- [x] write tests for saving and reading a document and its notes, wrong ranges, a closed question, and that autopilot does not answer after a note
- [x] run tests - must pass before task 2

### Task 2: Send the notes with the answer

**Files:**
- Modify: `internal/store/questions.go`, `internal/store/documents.go`, `internal/store/documents_test.go`

- [x] write the text of the notes as in "Text for the agent", with the quote from the saved copy
- [x] add the saved notes to the user's answer, in the transaction of `answer`; empty words are allowed only with notes
- [x] do the same in `SendOffer`, which answers the question without `answer`
- [x] compare the task's draft with the user's words without the notes, so that the draft is still cleared
- [x] write tests for: option with notes (without the recommended mark), own words with notes, only notes, neither, order and quotes, tabs and empty lines in the quoted line, a line of 100,000 characters, a second answer, an answer of autopilot, an offer that answers the question
- [x] run tests - must pass before task 3

### Task 3: Add the command `review`

**Files:**
- Modify: `internal/report/report.go`, `internal/report/report_test.go`
- Modify: `internal/launch/settings.go`, `internal/launch/launch_test.go`
- Modify: `internal/prompts/agent.md`, `internal/prompts/prompts_test.go`
- Modify: `cmd/taskhub/main.go`, `internal/e2e/e2e_test.go` (list of commands)

- [x] add `review`; share the reading of answers with `need`, and the check of the path with `copyImage`
- [x] allow it in `reportRules`
- [x] change the line in `agent.md` that tells the agent to give a plan with `need`, and describe `review` there: use it for a plan, a diff or a longer draft; save a diff to a file first; give an answer such as "Approve"; do not open webrev, revdiff or another page in the session, because the user does not see it; approval of a push, merge or publication still has no recommended answer
- [x] write tests for each kind, the name inside and outside the project, a missing file, a folder, an empty file, one that is too large or not UTF-8, a file of another hub also behind a symlink, and wrong answers
- [x] run tests - must pass before task 4

### Task 4: Turn a document into HTML with line numbers

**Files:**
- Create: `internal/server/document.go`, `internal/server/document_test.go`
- Modify: `internal/server/markdown.go`

- [x] add a second goldmark instance with the same parsers and the same safe links, but without hard line breaks
- [x] set `data-from` and `data-to` on headings, paragraphs, list items (from their text), table rows and rulers (both from `Pos`: goldmark 1.8.8 sets it for rows too, also if all cells are empty)
- [x] render code blocks, `text` and `diff` line by line; show front matter as code and keep the line numbers after it
- [x] write tests with a table of markdown cases and their expected lines: ordinary, nested and loose list, empty list item, ruler, table, empty table cell, quote, fenced and indented code, task list, front matter, CRLF line ends
- [x] write tests that script, raw HTML and a `javascript:` link in a document, a diff or a file name stay text
- [x] run tests - must pass before task 5

### Task 5: Add the routes

**Files:**
- Modify: `internal/server/server.go`, `internal/server/state.go`, `internal/server/actions.go`, `internal/server/server_test.go`
- Modify: `internal/store/page.go`, `internal/store/page_test.go`, `internal/store/questions.go`, `internal/store/documents.go`

- [x] add the two routes for documents, and allow an empty answer with saved notes; an outdated answer still gets 409 with the current question
- [x] give the name and the number of notes with each question, and the name with its entry in the conversation
- [x] write tests for each route: success, unknown question, question without a document, closed question (409 with the text of the notes), wrong notes, wrong hub name
- [x] write a test that the state and the task do not contain the text of the document
- [x] run tests - must pass before task 6

### Task 6: Show the document and take notes

**Files:**
- Create: `web/review.js`
- Modify: `web/embed.go`, `internal/server/server.go` (list of files), `web/index.html`, `web/style.css`, `web/view.js`, `web/app.js`, `web/logic.js`, `web/logic.test.mjs`
- Modify: `internal/demo/demo.go`, `internal/demo/work.go`, `internal/demo/demo_test.go`, `internal/server/server_test.go`

- [x] show the card with "Open document" and the number of notes, and the button at old entries in the conversation
- [x] show the document over the list and the right side, with the line numbers, the notes below their blocks and one note for the whole file; the polling must not close an open text field or move the document
- [x] save the notes with `logic.drafts` under a storage name of their own; a click or key in the document takes the question over from autopilot
- [x] send the notes with each answer: "Send notes", an option in the card, and the box; wait until they are saved before the answer goes, and do not send if that failed (`drafts.flush` also returns after a failure)
- [x] turn off the keys of the task while the document is open
- [x] include the notes in `close()` (another hub has the address) and in the saving when the page goes away
- [x] handle a question that is over: say so, and offer to put the notes into the text box, also one that was not saved yet
- [x] add a task with a markdown plan and one with a diff to the demo
- [x] write tests for adding, changing, deleting and sorting notes, the keys, the number on the card, a failed save before an answer, and a question that closes with an unsaved note
- [x] check `make demo` in light and dark themes, with a document of more than 1,000 lines, and by keyboard only (done with scripts and screenshots in headless Chromium and WebKit, because the Chrome extension was not connected; 5,600 lines)
- [x] run tests - must pass before task 7

### Task 7: Test the whole path

**Files:**
- Modify: `internal/e2e/e2e_test.go`, `internal/e2e/restart_test.go`, `internal/e2e/fakes_test.go`
- ➕ Modify: `internal/store/documents.go`, `internal/store/page.go`, `internal/server/state.go`, `web/view.js`, `web/logic.js`, `web/style.css` and their tests

- [x] ➕ show at the question's entry in the conversation how many saved notes were not sent, if the question closed without an answer; tests in the store, the server and `web/logic.test.mjs`
- [x] test: review → note → option → the agent gets the answer with the notes → finish
- [x] test that the file is deleted by the agent after `review`, and the document still opens
- [x] test an answer from the card after the page was loaded again, with the notes from before
- [x] test a restart of the server with unsent notes, and the end of the agent's session with an open review
- [x] test that the other hub cannot read the document or save notes
- [x] run tests with `-race` - must pass before task 8

### Task 8: Verify acceptance criteria

- [x] verify all points of the Overview and the page rules in "Technical Details"
- [x] run `make test`, `go test -race ./...` and `make lint`
- [x] verify that test coverage in `internal/` is at least 80%, without `internal/demo` (90.0% by all tests with `-coverpkg`)
- [x] check with the real agterm and Claude Code in a throwaway project and a test config: the command runs without a permission question; a review of a plan with 20 notes arrives complete; an agent that is asked for a plan uses `review` and not webrev or revdiff; record the results in `docs/checks.md`
- [x] open a copy of a real database of an older version with the new program, and check that tasks and conversations are there (version 1 became 3; 3 tasks, 89 messages, 7 questions and 19 deliveries before and after; `integrity_check` ok)
- [x] ➕ write the path of `taskhub` without quotes if it needs none (`internal/prompts/prompts.go`): with them Claude Code asked for each report with several lines, `review` too

### Task 9: [Final] Update documentation

- [x] update `README.md`: review a document, and that webrev opened by an agent still shows only in its session
- [x] update `CLAUDE.md`: how the database is upgraded, `web/review.js`
- [x] delete `docs/backlog/document-review-in-the-hub.md`; add one item for questions at a place of the document, and one for showing an open webrev
- [x] move this plan to `docs/plans/completed/`

## Post-Completion

**Update of the installed program:** `down` for each hub, build, `up --all`. Agents that run already do not know `review`; only new sessions do. An older taskhub refuses the upgraded database, so copy `~/.local/share/taskhub` first if you may want to go back.

**Manual checks:** use it for some days; note whether agents choose `review` at the right moments, and whether your planning skills still open their own review in the session.
