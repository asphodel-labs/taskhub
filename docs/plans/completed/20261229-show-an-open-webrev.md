# Show a webrev that is open in a session

## Overview

If an agent opens webrev in its session, the hub shows the document like one from `taskhub review`: a card "Needs your review", Open document, notes. The answer goes to the waiting webrev, so the agent goes on as if the user had answered in the session.

**Source:** `docs/backlog/show-an-open-webrev.md`.

**Not in this plan**
- revdiff and other terminal programs in an overlay. They have no page that the hub can read.
- Other HTML pages. The hub does not know what their answer must look like.
- Copying notes between the hub and the page in the session. The user answers in one of the two places.
- The router's own session.

`agent.md` still tells the agents to use `taskhub review`. This is for the case that a skill of the user opens webrev anyway.

## Checked on 2026-12-29 with agterm

A real webrev was opened on a session, read, and answered by command:

| Step | Observed |
|---|---|
| `agtermctl tree --json` | `htmlOverlays` has the page with `id`, `file`, `title` and `state: loaded`. `pane` is missing for a page over the whole session |
| `session overlay page --json` | About 300 KB of HTML. The element `doc-data` has JSON with `path`, `kind` (`markdown` or `text`) and the full `source` |
| `session overlay submit --value` | webrev ended with exit code 0 and printed the value |

Read in the source of webrev, not run: closing the page gives `dismissed`, and webrev then ends with exit code 2, which its skill describes as "Stop, change nothing". `submit` takes a session, not the id of a page.

## What the user sees

- **Card:** "Needs your review", the text "The agent opened NAME in its session and waits for your notes.", and Open document.
- **Two answers:** "Submit the review" and "Cancel the review". Neither is recommended, so autopilot never answers.
- **Notes:** Send notes and "Submit the review" send all notes to webrev. Without notes, "Submit the review" means that the document is fine.
- **Text box:** words written there go to webrev as a note on the whole file.
- **Answered in the session, or the page is gone:** the card closes at the next pass. Notes written in the hub stay available through "Put the notes into the text box", as today.

## Decisions

- **A question with the source `need` and a document.** Notes, merging and the page then work without a change. A new table `web_pages` (question, id of the page, pane, path) marks the question as one of a page. The page's id is unique there, so each page is shown at most once.
- **It never replaces a question.** While the task has an open question of an agent, the page waits. Otherwise a webrev of the second agent would close a question of the main one.
- **Submit first, then save the answer.** If agterm refuses, the question stays open with its notes and the user sees the error.
- **Look before the submit.** The hub reads the tree again and submits only if the same page is still there. A short gap remains, because `submit` cannot name a page.
- **Usually no message to the agent.** The conversation shows the answer, and the agent gets it from webrev. If its turn is over and no background work was reported, webrev may have been ended by its time limit. Then the hub also queues the answer as a message.
- **An approval from Chat is not tied to such a question.** It goes to the agent as a normal text. Otherwise it would close the question while the page still waits.
- **Notes in the format of webrev:** `## PATH:12-15 ( )` or `## PATH (file-level)`, then the text. As in webrev, a line of a note that starts with `## ` gets a space in front.
- **A page that is no webrev is read once.** If reading fails, the next try is after 10 seconds. A document over 512 KB is not shown, the same limit as for `taskhub review`.

## Tasks

### Task 1: agterm
- [x] `Page` gets `id`, `file` and `state`; new calls: read a page, submit a value, close a page, each with an optional pane
- [x] tests with the fake runner, also for a refused call

### Task 2: read webrev
- [x] new package `internal/webrev`: get the document from the HTML, write notes in webrev's format
- [x] tests: markdown, text, `</script>` in the document, another page, broken JSON, order of the notes, `## ` in a note

### Task 3: database
- [x] `web_pages.sql` with the next free version, an entry in `laterTables`
- [x] open the question for a page unless a need or silence is open; answer it without a message, or with one if the agent no longer waits; keep it out of `newestQuestion`
- [x] tests: second page, same page twice, open question stays, offer from Chat, upgrade

### Task 4: engine
- [x] find loaded pages in the sessions of active tasks, read new ones, open the question
- [x] close the question when its page is gone
- [x] tests: page appears and goes, no webrev, failed read, page after an answered question

### Task 5: answer from the page
- [x] the server submits or closes the page, then saves the answer; error if the page is gone or agterm refuses
- [x] page: check that Send notes, both answers and the text box work, change only what does not
- [x] tests for server and `logic.js`, and one whole path in `internal/e2e` with the fake agterm

### Task 6: check and document
- [x] `make test`, `make lint`, `go test -race ./...`
- [x] live check in a test hub with a minimized window: notes, no notes, cancel, answer in the session, answer after Stop; record in `docs/checks.md`
- [x] ➕ pass an empty answer as an argument of its own: `agtermctl` refuses `--value=`
- [x] `README.md`, `CLAUDE.md`, the sentence in `agent.md` that says the user does not see webrev; delete the backlog item; move this plan to `completed/`

## Risk

Other tasks in this repository may also add a database version. The one that is merged later takes the next number.
