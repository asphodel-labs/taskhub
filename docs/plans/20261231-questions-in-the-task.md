# Answer the questions of a document in the task

## Overview

An agent can ask about certain lines of a document (`taskhub review FILE ... --at '12-15: question'`). Today the card in the task only says "1 of 3 questions answered", and the user opens the document to answer.

After this change the card in the task has these questions itself, each with the lines that it is about. A simple decision no longer needs the open document. The document stays for notes and for longer reading.

- **Source:** `docs/backlog/questions-of-a-document-in-the-task.md`, left out of `docs/plans/completed/20261229-document-questions.md`.
- **Example:** agterm-hub (MIT) shows the questions of a review in its card, each with the text that it belongs to. This plan takes the idea, not the code.

## What the user sees

```
Needs your review
Is this plan right? I start with the table when you approve it.
[Open document] docs/plans/gift-cards.md   1 of 3 questions answered

  Line 13
  | The customer picks 25, 50 or 100.
  Are these the right amounts?
  (•) Yes  recommended
  ( ) Add 10 as well
  [Or answer in your own words        ]

  Line 28
  | ...

( ) Approve                                              ⌥1
[Send answers]
```

- **Order:** the questions stand below "Open document" and above the answers to the whole document.
- **Every question is visible,** one below the other, as in the document.
- **The lines** look as in the document: markdown rendered, a diff with its colors. If a question is about a part of a paragraph, the whole paragraph is there. A long part has a limited height and scrolls.
- **Pick and own words** work as in the document: a click picks, a click on the picked answer takes it back, own words replace a pick.
- **Send:** the button is "Send reply" when an answer to the whole document is picked, as today. Without one it is "Send answers" as soon as there is an answer or a note, and does the same as that button in the document.
- **Open questions do not stop the user,** as today: the card says how many are answered, and the agent is told which are not.

**Keyboard**
- `j` and `k` move through all answers of the card, also those of the questions about lines.
- Enter picks. A second Enter sends only at an answer to the whole document. At a question about lines it does nothing, as in the document.
- In the field for own words Esc, Tab and Cmd+Enter go back to the card. What was typed stays.
- Option+1 to 9 stay for the answers to the whole document.
- A task that opens has the focus at the first answer of its card. This is now the first question about lines, so Enter twice cannot approve a document whose questions the user has not passed.

## Decisions

- **One copy of the answers.** An answer in the task is the same note, with the number of its question, that the document saves. Card and document use the same object of the page (`reviews` in `web/app.js`), the same draft (`noteDrafts`) and the same request (`POST /api/documents/{id}/notes`). So a reload, a lost connection, two pages and "Take over" work as they do now, and an answer picked in the card is picked in the document.
- **The lines come with the document.** `GET /api/documents/{id}` already gives the questions and the notes. Each question also gets `about`: safe HTML of its lines. The page asks for it once, before it draws the task, so the card does not jump. `/api/state` and `/api/tasks/{id}` still have no text of a document.
- **The server cuts the lines out of the parsed document,** not out of the text. A row of a table keeps its header, a line of code stays code, and a list item keeps its number.
- **Answers from another page:** a question gets `saves`, a number that grows with each save of notes. If it changes and this page has nothing unsaved, the page reads the notes again. The number is the sum of `note_saves.number`, so the database needs no new version.
- **If the document cannot be read,** the card is as today: "Open document" and the count.

**Not in this plan**
- Notes in the task. They need the document.
- The questions of a review that is over. The conversation has the answers, and the document can still be opened.

## Development approach

- Code first, then its tests, in the same task. `make test` and `make lint` pass before the next task.
- The page has no automatic tests for its elements, only for `logic.js` and `commands.js`. The card is checked in a real browser with `serve --demo`, see task 4.

## Implementation Steps

### Task 1: Give the lines of each question

**Files:**
- Modify: `internal/server/document.go`
- Modify: `internal/server/state.go`
- Modify: `internal/server/actions.go`
- Modify: `internal/server/document_test.go`
- Modify: `internal/server/server_test.go`

- [ ] add `excerptHTML(document, from, to)`: the blocks that have one of the lines, with what they stand in; for a diff, a text, code and front matter the lines themselves
- [ ] if no block has the lines (an empty line), take the block that the question stands below in the document
- [ ] add `about` to the questions of `GET /api/documents/{id}`
- [ ] test: paragraph, heading, list item, nested and numbered list, row of a table, code, quote, front matter, diff, empty line, start of the file
- [ ] test: HTML in the document stays text, also in `about`

### Task 2: Tell the page that notes have changed

**Files:**
- Modify: `internal/store/questions.go`
- Modify: `internal/server/state.go`
- Modify: `internal/store/documents_test.go`
- Modify: `internal/server/server_test.go`

- [ ] add `Saves` to `Question`, the sum of `note_saves.number`, and `saves` to its JSON
- [ ] test: it grows with a save of each of two pages, and not with a save that arrives twice
- [ ] test: the task still has no text of the document and no note

### Task 3: Answer in the card

**Files:**
- Modify: `web/view.js`
- Modify: `web/review.js`
- Modify: `web/app.js`
- Modify: `web/keys.js`
- Modify: `web/logic.js`
- Modify: `web/style.css`
- Modify: `web/logic.test.mjs`

- [ ] read the document with the task if one of its open questions has questions in it, and again if `saves` has changed and nothing is unsaved here
- [ ] show the questions in the card with the same element as in the document, plus the lines
- [ ] share the drawing of an answer (picked, own words, height of the field) between the document and the card
- [ ] save an answer from the card through the notes of the document; also take the question over from autopilot
- [ ] draw the button as "Send answers" or "Send reply", and lock the answers while they are sent
- [ ] keys: movement, Enter, the field for own words, Option+digit, and the first focus
- [ ] test in `logic.test.mjs`: which button the card has, what Enter does at each kind of answer, and when the page reads the notes again

### Task 4: Test the whole path

**Files:**
- Modify: `internal/e2e/restart_test.go`
- Modify: `docs/checks.md`

- [ ] test with the real program: an answer saved as the card does it is in the document, and the agent gets it with its line numbers after "Send answers"
- [ ] check the page of `serve --demo` in a browser, wide and narrow, light and dark: pick, take back, own words, reload, open the document and go back, a change from a second page, send, keyboard, a question with autopilot on
- [ ] write what was checked to `docs/checks.md`

### Task 5: Update the documentation

**Files:**
- Modify: `docs/usage.md`
- Modify: `web/commands.js` (help, only if a key changes)
- Modify: `CLAUDE.md`
- Delete: `docs/backlog/questions-of-a-document-in-the-task.md`

- [ ] describe the questions in the task in "Review a document" and in "Keyboard" of `docs/usage.md`
- [ ] delete the backlog item
- [ ] move this plan to `docs/plans/completed/`

## After the merge

- The server must be started again to show the new page.
- Agents need nothing new: `--at` stays as it is.
