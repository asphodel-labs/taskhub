# Use the review of agterm instead of revdiff

## Result for you

- **Pull requests:** the button **Diff** takes the place of **Revdiff** in the Inbox. It opens the changes over the page of the hub. After Submit the page asks before anything goes to GitHub.
- **Agents:** an agent can ask you to review a diff, a folder or a worktree. The task shows "Needs your review" with the button **Open review**.
- `taskhub revdiff` and the program revdiff are no longer needed. **Changes** on the page and `taskhub review` for documents stay.

## Decisions

### 1. Two changes, one after the other

1. **Pull requests, and revdiff goes.** It also brings the calls to agterm that both parts need.
2. **Reviews of agents.** A new command, a new kind of question, and the texts for the agents.

Each part is useful alone and gets its own commit, database version, tests and code review. Task #61 changes the same files as part 2 (`internal/store/questions.go`, `internal/server/state.go`), but hardly those of part 1.

### 2. Pull requests: where you confirm

revdiff ran in a terminal, and `taskhub` asked there. The review of agterm has no such terminal. So after Submit, the page opens **Changes** of this pull request with the question that **Send notes…** already asks: all notes, the pull request, the account.

- The notes become the same notes as in **Changes**. Notes from there are in the review when it opens, and the other way round.
- This reuses the code that sends them: only what you confirmed, one review, no second send if the answer of GitHub is lost.
- A note at a line that GitHub does not show, or on a whole file, goes into the text of the review. The question lists it with a checkbox, as it does today for a note whose lines have changed. For these notes the box is ticked at the start.
- If you say no or close the page, the notes stay. The row in the Inbox then says "5 notes not sent".
- After new commits, the notes stay too. **Changes** already handles notes whose lines have changed.

### 3. Pull requests: Cancel and other ends

| End | Notes |
|---|---|
| Submit | Kept until you send or delete them |
| Cancel on the screen: agterm asks "Discard 5 notes?" | Deleted, also those that came from **Changes** |
| A command, or the window closes | Kept as the hub read them last, at most about 2 seconds old |
| Restart of agterm or of the hub | The review stays open, and the hub goes on with it |

agterm gives no notes back after a cancel (tried). So the hub reads an open review every 2 seconds.

### 4. Agents: the command

```
taskhub --hub NAME review-code 'question' --diff 'main...HEAD' [--dir PATH] [--at 'PATH:12-15: question']
taskhub --hub NAME review-code 'question' --folder PATH [--at 'PATH:12: question']
```

- `--diff` takes one or two revisions, as `git diff` does. `--dir` is the repository or worktree, by default the current folder of the agent.
- `--at` works as in `review`, with answers on lines that start with `- `. `PATH: question` is about a whole file, and `PATH:old:12: question` about a removed line.
- The question itself is in the card of the task. agterm accepts no question about a whole diff, only about a file in it (tried).
- The command opens the review in the session of the agent, so the agent learns at once about a wrong line or an empty diff. Then its turn ends.
- `review` stays the way for plans, drafts and other single documents.

### 5. Agents: what you see

- The task has a card "Needs your review" with the question, **Open review**, and how many notes and open questions there are. It counts under "Needs you". Autopilot never answers it.
- **Open review** moves the review over the page. **Later** in agterm puts it back, and the card stays.
- Submit in agterm wants an answer to every question, or a note on the file that says why not (tried).
- You can also answer in the text box of the task. The hub then closes the review and sends your words with the notes and answers written so far. This works with open questions too, and the agent is told which ones.
- The agent gets one message with path, side and lines of each note and answer. The same text is in the conversation.
- After Cancel, the agent is told that you closed the review without an answer, and that this approves nothing.
- If the question ends in another way, such as a new question of the agent, the hub closes the review and writes your notes so far into the conversation.
- The message says that a submit is feedback and approves no push, merge or publishing. If a command submitted the review and not you on a screen, the message and the conversation say that.

### 6. An agterm without `review`

- Diffs need agterm 0.50.0 and folders 0.51.0, by the release notes. The README names 0.51.0 as the tested version.
- The hub starts and works as before with an older one. It checks nothing at the start.
- **Diff** then says: "This agterm has no reviews. Update it to 0.51.0 or later, or use Changes."
- `review-code` tells the agent the same, and to save the diff to a file and use `review`.
- agterm 0.51.1 came out today. It fixes a crash at every start that an open review with an email address in markdown can cause. Your Mac has 0.51.0, so I recommend the update.

### 7. Not in this plan

- Reviews that an agent opens with `agtermctl review` itself. The agents are told to use `review-code`.
- The threads of GitHub in the review of agterm. They are in **Changes**.
- A button in the tab PRs. **Revdiff** was only in the Inbox too.

## Tried today with agterm 0.51.0

In a sample repository, over the session of this task, with commands and not with clicks:

| Case | Observed |
|---|---|
| Notes on removed lines, on a deleted file, on a renamed file | Path, `side: old` and lines come back. A renamed file has its new path on both sides, as GitHub wants it |
| Note far from a change, note on a whole file, note on a binary file | Accepted. The whole file has no `lines` |
| Cancel, and closing the overlay | `outcome: cancelled`, exit code 2, and the notes are gone |
| Folder that is a worktree, with a card and a note | Works. Paths are relative to the folder, without a side |
| Submit with open questions | Refused, and names them |
| Second review or file over the same session | Refused with "overlay already open" |
| Diff without changes, card without a path | Refused with a clear text |
| Writing old notes into a new review with `review note` | Works |

- **Read in the source of agterm:** Cancel on the screen asks before it discards notes. **Later** is only there for a review that is over another session. The diff ignores external diff programs of the git config.
- **Still open:** a restart of agterm or of the hub, a phone, and an older agterm. I check the restart of the hub in a test hub. The other three need you or stay under "Not checked" in `docs/checks.md`.

## Part 1: pull requests

### Task 1: agterm
- [x] `internal/agterm/review.go`: open a diff, read, write a note, cancel, and tell "no such review" from "agterm has no reviews"
- [x] tests with recorded replies of 0.51.0, and with an agterm without the command

### Task 2: notes and open reviews in the database
- [x] a table for the open review of a pull request: id, address, project, commits, and the notes with which it started
- [x] take over the notes of a review: new, changed and deleted ones; if a note was changed in **Changes** meanwhile, both texts stay
- [x] notes on a whole file; tests for each end in the table of decision 3, and for the upgrade

### Task 3: open and follow
- [x] the server fetches the commits as **Changes** does, opens the review over the page and writes the saved notes into it
- [x] a second click while it is open says so and opens nothing
- [x] the server reads open reviews every 2 seconds, also when no task runs, and closes those that ended
- [x] tests: submit, both cancels, agterm does not answer, restart of the hub, review unknown

### Task 4: page
- [x] button, "notes not sent", and the question after Submit in the page where you clicked
- [x] notes on a whole file and at far lines in **Changes**; tests in `web/logic.test.mjs` and `internal/server`

### Task 5: remove revdiff
- [x] `cmd/taskhub/revdiff.go`, `Review`, `parseNotes` and what only they use in `internal/pullreview`, `OpenProgram`, the route, and the README entry
- [x] no notes of revdiff wait on your Mac: `reviews` in the folder of your hub is empty

## Part 2: agents

### Task 6: command and question
- [ ] `review-code` in `internal/report`, its permission rule, and cards for `--at`; if the question cannot be saved, the review closes again
- [ ] a table that ties a question to its review, with the notes read last
- [ ] tests: diff, folder, wrong line, empty diff, slot taken, old agterm

### Task 7: answer
- [ ] the engine turns the end of a review into one message; tests for submit, cancel, a submit by a command, and an answer that agterm no longer has
- [ ] an answer in the text box, and a question that ends in another way
- [ ] **Open review** in the server and on the page, with the text for a taken place; one whole path in `internal/e2e`

### Task 8: texts and documents
- [ ] `agent.md`, `CLAUDE.md`, `docs/usage.md`, README and `docs/checks.md`, in each part for what it changes
- [ ] delete `docs/backlog/changes-in-the-review-of-agterm.md`, move this plan to `completed/`

## Checks for both parts

- [ ] `make test`, `make lint`, `go test -race ./...`
- [ ] a run in a test hub with a window of its own, without your hubs
- [ ] review with `revmux` until no real problem is left
