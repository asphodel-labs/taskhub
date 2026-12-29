# Questions of the agent at a place of the document

## Overview

With `taskhub review` an agent can also ask questions about certain lines of the document. Each one is a card below these lines. The user picks an answer or writes one there, and the agent gets all answers and notes in one message, with the line numbers.

- **Problem:** today a review has one question about the whole document. Other questions stand in the document or in that one question, and the user answers them with notes.
- **Source:** `docs/backlog/questions-in-a-document.md`, and the section "Решения я принимаю в контексте" of the article: the agent attaches its questions as cards below the place, the user picks an answer or uses own words, and one Submit sends everything with line numbers.

**Not in this plan**
- The article also shows these questions in the task itself, each with its paragraphs, so that the user need not open the document. This becomes a new backlog item.

## What the user sees

- **Card of the task:** next to "Open document" stands "1 of 3 questions answered · 2 notes".
- **Document:** below the lines is a card with the question, its answers to click, and a field for own words. The recommended answer is marked, but not picked.
- **Send:** "Send notes" becomes "Send answers" if the document has questions. As today, everything also goes with an answer picked in the task.
- **Questions without an answer do not stop the user.** The page shows how many are open, and the agent is told which ones.
- **After the end of the question** the cards show the answers and can only be read. Answers that were not sent can be put into the text box, as notes today.

## What the agent writes

```
taskhub review docs/plan.md 'Is this plan right?' 'Approve' --at '12-15: Keep the old format?
- Yes, for one release (Recommended)
- No' --at '40: What should the button be called?'
```

- `--at` can be repeated. It starts with a line or a range of the file, then a colon and the question.
- The lines at its end that start with `- ` are the answers. They are optional and follow the rules of the answers of `need`.
- The lines must exist in the file.

The agent gets:

```
Approve

Answers on docs/plan.md:

## lines 12-15
> The first line of this paragraph
Question: Keep the old format?
Answer: Yes, for one release

## line 40
> The button
Question: What should the button be called?
Not answered.

Notes on docs/plan.md:
...
```

## Decisions

- **An answer is saved as a note with the number of its question.** So saving, two open pages, a lost connection, a restart, `held` and unsent notes work as they do for notes, without a second mechanism. The text is the picked answer without its mark, or the user's own words.
- **Autopilot answers only if every question has a recommended answer.** It then sends all of them. `review` refuses a recommended answer for the whole document if a question at a place has none, and says which one. This keeps the rule that a question without a recommended answer waits for the user.
- **The card stands below the last block that starts at or before the last line of the range.** So a range that ends in an empty line or at the end of a code block also has a place.
- **The database gets a new table and version.** It is version 5 today. Other running tasks may also add a version; the one that is merged later takes the next number.

```sql
CREATE TABLE document_questions (
    question_id INTEGER NOT NULL REFERENCES documents (question_id),
    number      INTEGER NOT NULL, -- from 1, in the order of the command
    line_from   INTEGER NOT NULL,
    line_to     INTEGER NOT NULL,
    text        TEXT    NOT NULL,
    options     TEXT    NOT NULL, -- JSON
    recommended INTEGER,          -- position in options
    PRIMARY KEY (question_id, number)
) STRICT;
```

A note gets the field `question`: the number of the question that it answers, or 0 for a note of the user.

## Implementation Steps

Each task has its tests, and `make test` and `make lint` pass before the next one.

### Task 1: Save the questions and send the answers

**Files:** `internal/store/document_questions.sql` (new), `store.go`, `documents.go`, `questions.go`, `page.go` and their tests

- [x] add the table and the version; test the upgrade from each older version
- [x] save the questions with the document, in one transaction
- [x] add `question` to a note; check that the question exists and has these lines; allow a note and an answer on the same lines, also when two pages are merged
- [x] write answers and unanswered questions into the text for the agent; an empty answer without any note is still refused
- [x] let autopilot send the recommended answers
- [x] count the questions and answers for the page

### Task 2: Add `--at` to `review`

**Files:** `internal/report/report.go`, `internal/prompts/agent.md` and their tests

- [x] read and check `--at`; an error names the question and says what to change
- [x] refuse a recommended answer for the whole document if a question has none
- [x] describe `--at` in `agent.md`: use it for a decision about a certain place, and do what is right with questions that were not answered

### Task 3: Show the cards

**Files:** `internal/server/state.go`, `actions.go`, `web/review.js`, `view.js`, `logic.js`, `app.js`, `style.css`, `internal/demo/work.go` and their tests

- [x] give the questions with the document, and the counts with the task
- [x] show the cards, save a pick or own words as a note does, and let a click on the picked answer take it back
- [x] keyboard: Tab reaches the card, arrows and Space pick, Esc in the field goes back to the block and not to the task
- [x] show the counts, the new name of the button, and the cards of a question that is over
- [x] add questions to the plan in the demo; check it in light and dark themes and by keyboard

### Task 4: Test the whole path and update the documentation

**Files:** `internal/e2e/e2e_test.go`, `README.md`, `CLAUDE.md`, `docs/checks.md`, `docs/backlog/`

- [x] test: review with questions, restart of the server, answer from the task, text that the agent gets; answers from two pages are tested in the store
- [x] check with the real Claude Code that `--at` with several lines runs without a permission question
- [x] update the documentation, delete the backlog item, add the one for questions in the task itself
- [x] move this plan to `docs/plans/completed/`

## After the merge

Agents that run already do not know `--at`; new sessions do. An older taskhub refuses the upgraded database.
