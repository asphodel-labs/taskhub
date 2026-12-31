# How to use taskhub

For the install, the config and the first start see the [README](../README.md).

- [Keyboard](#keyboard)
- [Daily use](#daily-use)
- [Settings](#settings)

## Keyboard

The whole page works without a mouse. `?` shows all keys. While a text box has the focus, all keys type; Tab or Esc leaves it. If the list of skills is open, Esc closes only the list.

| Key | What it does |
|---|---|
| `j` `k` or ↓ ↑ | Move through the rows of the list, the answers of a question, the paragraphs of a document or the lines of changes. Where there is nothing to choose, they scroll |
| `l` or → or Enter | Open the row with the cursor. A pull request without a task opens its changes |
| `h` or ← | Back to the list. The task stays open |
| `]` `[` | Open the next or previous task of the list, as the filters and the search show it. In changes: the next or previous file |
| `gg` `G`, Ctrl+D Ctrl+U | Start and end, half a page down and up |
| `i` | Text box |
| `/` or Ctrl+F | Search. Enter goes to the first row found. Esc clears the search and goes back to the list |
| Space, then a letter | `t` Tasks, `d` Done, `p` PRs, `i` Inbox, `c` Chat, `s` Stats, `n` new task, `u` next that needs you, `o` open the session, `r` read the document, the review or the changes, `y` copy the link. After half a second a popup shows them |
| `:` | Commands: what the buttons do for the row with the cursor, the open task, document or changes. Type a part of the name, then Enter |
| Esc | Close what is in front |
| Tab, Shift+Tab | Next, previous button or link |

- On an answer Enter picks it, and a second Enter sends it. In a document Enter only picks: `:send` sends all answers and notes.
- At a question about lines of a document, also in the task, Enter only picks too. `i` goes to the field for your own words, and Esc leaves it. In the task, Enter then goes back to it. Tab leaves it too: in the task it goes on to the next question, and at the end to the button that sends. In the task, Option+1 to 9 pick an answer to the whole document.
- In changes Enter writes a note on the line. `v` marks a line first: the note is then for all lines from there.
- Letters count by their place on a US keyboard, so they also work with another layout, such as a Cyrillic one.
- Moving through the answers keeps the question from autopilot. A key that only leaves the question does not.
- `:` and Enter alone do nothing: type or choose a command first.

## Daily use

**New task.** Write it in the box at the bottom. Enter sends, Shift+Enter starts a new line, and an image can be pasted. The router, a Claude session under the page, looks at your images, chooses the project and prepares a form. You need not name the project if the text makes it clear.

**Check and submit it.** The form opens on the right side. No task and no session exist until you submit it.

- You can change the project, the title and the description. The description starts with your words, unchanged. Below them the router says the same in more detail, with open points as questions.
- **Brainstorm first**, **Write a plan first** and **Final review** add these steps to the first text of the agent, in this order. They use the skills in `brainstorm_skill`, `plan_skill` and `peer_review_skill`. Without one, the agent gets a plain instruction.
- **Peer chat** tells the agent to talk with another agent while it analyzes, plans and implements, with the skill in `peer_chat_skill`. Only with this option the hub starts the second agent of `agent.second` in the right pane. If no other agent is available, it goes on alone and says so in the result.
- **Final review** repeats until no real problem is left. If its skill is not available, another agent reviews the changes, and the result says so. A task that changes no files gets no review.
- The agent gets the title, your description and the steps, exactly as you submit them. Images of your message go along.
- If you are typing, reading a document or answering a question when the form comes, it waits at the top of the list and counts under "Needs you". Esc closes an open form, and it stays there too.
- After you submit it, the page stays where it was: in Chat, in the Inbox or in the task that was open. Click the new task when you want to see it.
- Your changes are saved while you type. If two pages change the same form, the last change counts.
- **Discard** drops the form. Your message stays in Chat.
- Autopilot never submits a form. Submitting does not allow a push or a merge.
- **Start review** and **Start task** in the Inbox start at once, without a form.

**A task that an agent proposes.** The agent of a task can propose a new one: a part of its work, work for another project of the hub, an optional fix, or something for later. It comes as the same form, and nothing starts until you submit it.

- Chat shows the proposal with its text and the links "open the form" and "discard it". The form also waits at the top of the list, and says which task it comes from.
- It opens by itself only if no task and no changes of a pull request are open, and you are not typing.
- The agent does not wait for you. If its task is still running when you decide, it gets a note with its next step: submitted, with the number of the new task, or discarded. The note never wakes it. Otherwise the decision is only in the conversation of its task.
- Something for the backlog is an ordinary form: leave it in the list until you want it, or discard it.

**Follow a task.** The list shows the stage, the steps and the estimated time. Click a task for its conversation. A text that you write there goes to its agent, also while it works or after the task is finished. The notes that tell the agent about other started tasks take one closed line: click it to read them.

**Reviews in the list.** A task that you started with **Start review** in the Inbox has the mark "Review". The tab Done, and the tab Tasks as soon as there is one, have a choice: all tasks, only reviews, or no reviews. The page remembers it after a reload. New tasks to submit are always shown. The button "need you" at the top sets it back to all tasks, so that you see every task that it counts.

**Check.** When an agent finishes, its task waits in the list as "Check: completed", "Check: failed" or "Check: answered", and counts under "Needs you". Read the result, then click **Done** to move it to the tab Done. If something is missing, write it to the task: the agent goes on, and the task comes back to you with the next result. Autopilot never confirms a result. The session stays open until you click Done. A task that its agent marked as done does not wait, and its session can close without your click: see **Done by agent** below.

**The tab Done** has the task that became done last at the top. For the order, and for the last 24 hours that the tab shows at first, the time of your click on Done counts, not the time of the result. A second choice shows only one project, or splits the list by project. The page remembers it after a reload.

**Done by agent.** An agent can mark its task as done itself, so that it does not come back to you only for a click. It is told to do this only in two cases:

- You told it to finish or close the task, such as "finish the review".
- It did the last step that you approved, such as the merge, and nothing is left for you to read, decide or do.

The task then goes directly to the tab Done with the label "Done by agent". Everything else is as after your own click: the session closes, and worktrees whose work is merged are removed. If something is missing, write it to the task, and it opens again.

**Done, but not in use yet.** A finished task shows what is left:

- **Not merged**: the main branch lacks commits of its branch. The task stays in the list, also after a day, until they are merged.
- **Merged, not pushed**: the work is only in your local main branch. A repository without a main branch on `origin` never shows this.
- **Session open**: the session of the agent is still there after you clicked Done.
- **Worktree kept**: the hub did not remove a worktree of the task. The task stays in the list and says why.

The agent names its branch with the result, and is told to ask you before that what happens with an unmerged one. The hub checks the branch with git every 15 seconds while the page is open, and reads `origin` as you fetched it last. A pull request of the task that was merged on GitHub counts as merged and pushed. The hub cannot see whether something is installed or deployed: the agent is told to write that in the result, after "To use it:".

**Worktrees.** The hub notes which worktrees the agent of a task makes with `git worktree add` or the tool EnterWorktree, and an agent can name one that the hub missed. After you clicked Done, the hub checks them every minute while the page is open, and removes one if all of this is true:

- No other task that has used it is open, and no session of its tasks is left.
- No pull request of its tasks is open.
- Its work is in the main branch, also after a squash merge, or in a pull request of the task that was merged into the default branch. A worktree in which nothing was committed, such as for a review, needs no merge.
- No other worktree is inside it.
- It has no changes that are not committed, and no new files. Files that git ignores, such as `bin/` or `.env`, are deleted with it.

With the worktree goes its local branch, if its changes are in the main branch or in that pull request. The hub never deletes the main branch, or anything on `origin`. It does not touch worktrees that no task has made or named. To find a squash merge without a pull request of the task, it needs git 2.38 or later.

**Use a skill.** Type `/` in the box of a task. The list shows the skills that its agent has: yours, those of your plugins and those of the project. Keep typing to search, ↑ and ↓ move, Enter or Tab takes the name, and Esc closes the list. Add what the skill needs, and send it.

- The hub asks Claude Code for the list each time you type `/`, without a prompt to a model. If that fails, the box says so, and a name that you type yourself still works.
- Commands that are built into Claude Code are not in the list, see "Good to know".
- There is no list for a new task, and none while a question is open.

**Answer.** "Needs you" at the top counts what waits for you:

- a question of an agent: click an answer (or press Option+1 to 9 and then Enter, or see [Keyboard](#keyboard)), or write your own
- a document or changes to review, see below
- a permission that Claude Code asks for
- an approval that you wrote in Chat, such as "push it": the agent gets it only after your click under the task
- a finished task to check, see above

**A task that waits.** An agent can wait for something other than you, such as a build or a check tomorrow. The task then shows "Waiting" and what it waits for. You need to do nothing.

- If the agent gave a time, the task shows it, as in "Until tomorrow 09:00". Until then the task does not ask for your attention. Then the hub wakes the agent: it checks, and goes on, finishes, asks you or waits again.
- If it gave no time, the task stays quiet as long as something of the agent runs in the background. Otherwise the hub finds out what the stop means, and asks you if that is not clear.
- You can write to the task at any time. To change the time, tell the agent.
- The session must stay open: the hub cannot wake an agent whose session is closed. If the agent does not wake up, the task asks you.

**Snooze a task.** Snooze… hides an open task that you want to deal with later: for 1 or 4 hours, until tomorrow 09:00 or until Monday 09:00.

- Until then it is not in the list and does not count under "Needs you", also if its agent asks something. The filter "Snoozed" and the search show it.
- The agent goes on, and so does autopilot if it is on. The session in agterm stays in the sidebar.
- The task comes back at that time. It comes back earlier if you answer it or write to it on the page or in Chat, or click Bring back.

**Review changes or a folder.** An agent can ask you to review a diff, or the files of a folder or worktree, in the review of agterm. The task then has a card "Needs your review" with the button **Open review**. It needs agterm 0.51.0 or later.

- **Open review** shows it over the page. **Later** in agterm puts it back, and the card stays. Without the button you find it over the session of the agent.
- The card shows how many notes you have written and how many of the agent's questions you have answered. The hub reads both every few seconds.
- **Submit** in agterm sends the agent your notes and answers in one message, with path and lines. The same text is in the conversation. agterm wants an answer to each question, or a note on its file.
- You can also answer in the text box of the task. Your notes and answers go with it, also when questions are open, and the review closes. What the hub had not read before that is only in the conversation.
- **Cancel** tells the agent that you gave no answer. The notes are gone, after agterm has asked.
- A submit is feedback. It approves no push, merge or publishing, and the agent is told so.
- If the review closes in another way, such as with the session or because the agent asks something new, your notes so far are in the conversation. If a command submits it instead of you, the agent is told that it is not your answer.
- Autopilot never answers a review of changes.

**Review a document.** An agent can ask you about a plan, a diff or a draft. The task then has a card "Needs your review" with the button Open document.

- The document covers the page. Click a paragraph or a line to write a note, or "Whole file" at the top for a note on all of it. With the keyboard: `j` and `k` move, Enter writes a note, Tab or Cmd+Enter keeps it, and Esc goes back to the task. While you write a note, Esc cancels what you typed.
- The agent can also ask about certain lines. The card in the task shows each such question with the lines that it is about: pick an answer, click it again to take it back, or write your own. Send answers sends them, also without an answer to the whole document.
- The same questions stand in the document, each below its lines. The answers are the same in both places: what you pick in the task is picked in the document, and the other way round.
- The card in the task says how many you have answered. You can send with questions still open; the agent is told which ones. Autopilot answers a document only if each question in it has a recommended answer.
- Send notes, or Send answers if the document has questions, sends only your answers to the questions about lines and your notes. To add an answer to the whole document, go back to the task: they go with every answer that you give there, with one that you pick, your own text, or an approval from Chat. The agent gets them in one message, with the line numbers.
- The notes stay when you go back to the task or load the page again. After the first note autopilot does not answer this question any more, also if you delete the note.
- The document can be open in two pages: the hub keeps the notes of both. If both change the same note, it gets both texts, and the page says so. If the hub cannot save your notes, the page says so too: they are then only in that page.
- A question can end without your answer, for example because the agent asks a new one or its session ends. The conversation then says how many notes "were not sent with an answer". Open the document there and click "Put the notes into the text box" to send them as a text.
- The hub shows a copy from the moment of the question. The file must be text in UTF-8 of at most 512 KB.
- The agents are told to use this instead of webrev. If an agent opens webrev itself, the hub shows its document in the same way, with the answers "Submit the review" and "Cancel the review". Your notes, and words in the text box, go to webrev. You can also answer in the session: the card then goes away. The card waits while the task has another question for you.

**Read a file.** If an agent or the router names a file in backticks or in a link, and the file exists, its name is a link. A click opens the file in an agterm panel over the page, at the line if the name has one, as in `src/list.go:42`.

- Only files inside the hub's root open. A relative name starts in the folder of the task's project, and in Chat in the root. The agents are told to give the full path for a file in a worktree; if one does not, you see the file of the project folder, which can differ.
- Markdown is shown rendered, from its start. Pictures and PDFs open too. agterm decides by the name which other files it shows: not HTML, SVG or `go.mod`, for example. The page then says "Agterm cannot show this file".
- Close the open file before you open another one.

**On a phone** the page shows one view at a time: the list with the box below it, Chat, Stats, or a task, which you close with ×. When nothing is open, the last working day takes the place of the list. The overview of the last 24 hours needs a wider screen.

**Chat** has what you wrote to the hub, and the router's answers. Ask there about your tasks. The router cannot run a skill: a text such as `/pr 12` becomes the form of a new task, whose agent runs it.

**Autopilot**, for one task or for all, gives the recommended answer after 10 seconds, unless you take over or write to the agent, on the page or in its terminal. If you write before the agent has the answer of autopilot, that answer is withdrawn and the question is open again. It does not answer permission requests or questions without a recommended answer. The agents are told to ask for push, merge and publishing without one.

**Pull requests.** The tab PRs shows the open pull requests that your tasks created on github.com, and for a day those that were merged or closed. A task shows its own at the top. A review started with **Start review** or `start-review` shows the one that it reviews there, with its state as long as the Inbox finds it. After them come your other open pull requests in the repositories of the hub's projects, without a task. They come from the check of the Inbox: those among the 500 open ones of these repositories that changed last, or that are assigned to you.

- The hub notices `gh pr create` in a task's session. If an agent creates one in another way, it reports the address.
- You see the checks, conflicts, the review and the comments. The hub asks GitHub every 2 minutes while the page is open, and when you click Refresh.
- **Resolve conflicts**, **Address comments** and **Fix checks** send a prepared text to the agent of the task, also if the task is finished. The click allows the agent to push normal commits to the branch of that pull request. It must still ask before it force-pushes, merges or writes on GitHub.
- **The agent follows its pull request.** Every 2 minutes, also while the page is closed, the hub tells the agent of a task about new commits, comments and reviews in the pull request that it created, or that it reviews after **Start review**. The agent then reads them on GitHub.
  - In your own pull request it prepares local fixes for clear mistakes and proposes answers. It must ask you before it works on somebody's opinion, pushes, or writes on GitHub.
  - After comments or a request for changes, a review waits for the author and asks nothing of you. The agent cannot finish it while the pull request is open, unless it says that the review is over: after you approve the pull request, when nothing is left for the author, or when you end the review.
  - Such a review waits without a time: only news in the pull request or a message from you wakes the agent. If you wrote the review on GitHub yourself, tell the agent. The days of waiting do not count as work.
  - In a review it checks the changes and tells you what is left. New commits and comments count as soon as you have written a review or a comment there. A change of the checks from failed to passed, or back, always counts.
  - When the pull request of a review is merged, the hub marks the task as done and closes its session, also if you have opened it or `close_after_hours` is `0`. Its worktree then goes as usual. If you opened a second pane in it, the session stays open. It waits while the agent works, a text of yours waits, or you have the session open. A question of the agent that is still open is closed. A task that has an open pull request of its own goes on.
  - When it is closed without a merge, the hub tells the agent, which finishes the review. You then click **Done**. If it is opened again before that, the agent hears that too.
  - Commits, comments and reviews from the account of `github_user` do not count: your agents use it too. From bots only reviews and comments at lines count.
  - Nothing happens after you clicked **Done**, or while the task has no session. If you go on with the task, the agent hears what it has missed.
  - **Follow PR** at the top of a task switches this off for that task. Then nothing wakes a review that waits, also not a merge.
  - A review that you started in another way than with **Start review** or `start-review` is not followed.
- The name of a pull request, such as `shop#12`, is a link to it. agterm asks, and then opens it in the browser of the device that shows the page. **Copy link** copies its address. **Mark ready** changes that on GitHub at once, **Make draft** after a question. The new status shows as soon as GitHub has accepted it.
- **Description** shows what the author wrote about the pull request in its place, in the tabs PRs and Inbox and at the top of a task. The hub asks GitHub for it at each click.
- The number of open review comments counts the first 100 threads. One without a task shows no comments.

**Inbox.** The tab Inbox lists open pull requests, issues and discussions on github.com that wait for you: your review is requested, also through a team, the item is assigned to you, or somebody mentions you. The tab and its filter **For you** show the same numbers: in "6 (4)", 6 items wait for you, and 4 of them have no task in the hub yet.

- It lists only repositories that are a git remote of a project of this hub. For a fork, add the original repository as a second remote if you want its items too. After a repository was renamed on GitHub, correct the address of the remote.
- **Start review** and **Start task** start a task in that project with a prepared text. The agent must ask before it pushes, merges or writes on GitHub. A review runs the skill in `review_skill`. Without one, the agent is told to run no tests on your Mac and to read the results of the CI.
- `taskhub --hub NAME start-review LINK` starts the same review from the link of a pull request, without a click, for example from a hook of another program. It also takes one that the Inbox has not found yet.
  - It starts nothing if no project of the hub has the repository, or if the pull request is merged or closed. It then says why and exits with 1.
  - If a review of the pull request is open, or waits for your check, it only names that task. After you clicked Done, it starts a new one.
  - If the hub does not run, the review starts with the next `up`.
- Each row shows the author, the time of the last change and the labels. A label always has the same color in a hub.
- A click on the name of a project collapses its items to that line, and another click shows them again. The number beside the name counts the items that match the search and the filters. The browser remembers what is collapsed.
- The filters show only what is ready or only drafts, only people, only bots or one author, and one label. Issues and discussions count as ready. An author is a bot if GitHub says so. The filter for drafts appears when the list has a draft. The list of labels puts labels such as `area/search` into the group `area`, below those without a group.
- **Changes** shows the changes of an open pull request in the page, also on a phone. The tab PRs has it too.
  - A click on the head of a file or of a change collapses it. A file with more than 1,000 changed lines starts collapsed. The browser remembers what is collapsed.
  - The threads of GitHub are below their lines. **Reply**, **Resolve** and **Reopen** go to GitHub at once, from the account of `github_user`. A thread whose lines are gone is at the top of its file, or above all files if that is gone too.
  - Click a line to write a note, and Shift-click a second one for all lines between them. The hub saves notes while you type. **Send notes…** shows them and asks. Then they go to GitHub as one review, which neither approves nor asks for changes.
  - After a push, a note whose lines have changed is at the top of its file. It is sent only if you choose to put it into the text of the review.
  - If you change the same note on two devices, both texts stay as notes.
  - If the answer of GitHub is lost, the page says that the notes may have arrived. Look there, and then remove them, or put them back and send them again.
  - While you have an unfinished review on GitHub, the hub sends no notes and replies.
  - Pictures in comments are not shown.
- **Diff** shows the changes of a pull request in the review of agterm, over the page. It needs agterm 0.51.0 or later.
  - The notes are the same as in **Changes**: those that you have not sent are in the review, and the hub reads what you write there about every 2 seconds. A note whose lines have changed since stays only in **Changes**. Several notes at the same lines become one there.
  - After Submit, the page where you clicked **Diff** opens **Changes** and asks whether the notes go to GitHub, as **Send notes…** does. If you say no, they stay, and the row in the Inbox says how many were not sent.
  - If the pull request leaves the Inbox before the notes are sent, for example because it was merged, the page shows them, so that you can copy them. Each browser in which the page is open shows them once, also if you clicked **Diff** in another one or have loaded the page again. Nothing goes to GitHub then. The page does not do this while the tab PRs has the pull request as open: the notes are in **Changes** there.
  - A note at a line that GitHub does not show, or on a whole file, goes into the text of the review. The question has a box for it, which is ticked at the start.
  - Cancel discards the notes, after agterm has asked. Notes from **Changes** that are in the review are then gone too. If the review ends in another way, such as with its window, the notes stay.
  - Your clone keeps its files and branches: only commits are fetched.
- **Approve…** reads how the pull request is now, shows its last commit, checks and conflicts, and asks. Then it approves exactly that commit, from the account of `github_user`. No agent takes part.
- A pull request shows its CI (passed, failed or running, for all checks of the last commit) and how it is: changes requested, draft, conflict, in the merge queue, approved, or pending review. These words also work in the search. If GitHub does not answer in time for some, they have no status until the next check.
- **Merge…** reads how the pull request is now and asks. You choose a merge method that the repository allows; your last one there comes first. Then GitHub merges exactly the commit that you saw, from the account of `github_user`. If it cannot be merged, the page says why. Checks that fail but are not required do not stop it.
- While checks run that the merge waits for, **Merge…** offers auto-merge, if the repository allows it. GitHub then merges without another question as soon as the rules are met, which can include later commits. To take it back, use the page of the pull request on GitHub.
- If the base branch has a merge queue, **Merge…** adds the pull request to the queue, at exactly the commit that you saw. The queue has its own merge method, so you choose none. While checks run that it waits for, auto-merge adds it to the queue later. While a pull request is in the queue, **In merge queue…** takes the place of **Merge…**. It asks whether to take the pull request out. The tab PRs and the page of a task have this button too.
- The name of an item is a link to it, and **Copy link** copies the address of a pull request, as in the tab PRs.
- **Other PRs** lists the other open pull requests among the 500 of the same repositories that changed last. They do not count in the numbers on the tab.
- **Mark ready** changes that on GitHub at once, **Make draft** after a question. The new status shows as soon as GitHub has accepted it.
- **Hide** removes an item until something changes in it on GitHub. An item that no longer waits disappears by itself.
- Your own pull requests are never in the Inbox. They are in the tab PRs.
- The hub asks GitHub as for the pull requests, with the account of `github_user`, and reads the last 100 items for each reason.

**Stats.** The tab Stats shows the last day on which a task was finished: how many were done, the hours of work, what ran at the same time, the stages that took the time, and how much code changed. When nothing is open, the tab Tasks shows it too.

- At the top, only in the tab Stats, is how full the hub is now: the open sessions of tasks, `max_sessions`, which is how many may be open at once, and the queued tasks. A `?` means that agterm did not answer.
- Time in which a task waited for you, or was closed, is not work. Click a bar to open its task.
- The code is what everyone committed on that day to the main branch of the projects that had work, without merge commits. taskhub reads the local branch and the one of `origin` as you fetched it last.
- Tasks without a result are not in the numbers, also those whose session was closed.

**Buttons of a task.** Open session shows its terminal, Stop interrupts the agent, Close session ends it, and Start again continues a task whose session was closed: the new agent gets your waiting text or, if there is none, a note of the hub to read the conversation of the task and go on. A finished task closes its session by itself after you clicked Done, if you never opened it and it has no second agent.

**Old sessions of done tasks** close by themselves too, 24 hours after you clicked Done, or after you last had the session open or its agent last worked, if that is later. `close_after_hours` in the config changes the time. The task, its result and its conversation stay on the page. If you write to it again, a new agent starts, which can read that conversation. This also applies if Claude has already ended in the session, such as after a restart of the Mac. A session stays open while:

- a pull request of the task is open, or its branch is not merged,
- a text or a question of the task is open,
- an agent reports work, or something runs or may run in the background, such as after you interrupted the agent,
- its agent has ended, but you went on in the same Claude, such as with `/clear`, or another program of yours runs in the left pane, where the agent was,
- you have it open, or it has a terminal that the hub did not open.

**Place in agterm.** The hub opens the session of a task in the workspace `projects`, below the first session there in the folder of the project. If there is none, it opens one first. `workspace` in the config changes the name. Sessions that are already open stay where they are.

**Limit of open sessions.** A hub has at most 25 sessions of tasks open. `max_sessions` in the config changes that. Another task then shows **Queued**, and starts by itself as soon as a session is free.

- The queue goes by the number of the task, the lowest first. A done task that you write to again keeps its number. If its session is still open, it does not wait.
- Each open session of a task counts, also after its agent ended. The router, the sessions of the projects and your own sessions do not count.
- While a task is queued, the hub closes sessions of done tasks earlier than `close_after_hours`, also if that is `0`: the one that you or its agent used longest ago goes first. One with a second agent stays for an hour after its last use.
- The reasons above still keep a session open, with one exception: if no other session can close, one with a branch that is not merged or an open pull request closes too. The branch and the pull request stay.
- If agterm could not close a session, no other one closes early until it is gone. Close it yourself.
- If you set a lower limit, no work is stopped. New tasks wait until enough sessions have closed.
- The time in the queue does not count as work.

A right-click on a task in the list shows the same buttons in a menu, without opening the task. A task without buttons, such as a finished one whose session is closed, has no such menu.

**A second agent** starts only for a task that you submitted with **Peer chat**. It does not report to the hub, but the hub reads the questions on its screen, such as a permission for a command, and shows each one after a few seconds. Your click presses the key of that answer, if the question is still on the screen. Autopilot never answers these. Checked with Codex and Claude Code.

- If a part of the question is not on the screen, or if it has no numbered answers or allows several, the hub only shows it. Open the session to answer.
- A question for which you must type your own words is answered in the session too.

**Good to know:**

- taskhub pastes your text into Claude's input line when the agent is idle. It waits while there is a dialog. If other text is in the input line and stays the same for 30 seconds, the hub presses Ctrl-S there: Claude Code sets the text aside, and puts it back after your message. It keeps only one such text, so the hub leaves the input line alone if one is set aside already. It also leaves a shell command that starts with `!`, and a text with a word that starts with `/`, `@` or `:`. While a text for the router waits for a reason like this, Chat says so at the top and its tab is marked. A key that you press in that terminal at the same moment can still mix with the text. The hub then shows "May not have been read" instead of sending it again.
- This also works while a phone or another Mac controls the session in agterm. The session stays under its control.
- Commands that are built into Claude Code, such as `/compact` and `/clear`, end with "May not have been read" when the hub pastes them into the idle agent, because Claude Code does not confirm them. Open session and look whether the command had its effect. One that you send while the agent works can reach it as text: then it is not run, although the hub shows it as read. Your own skills, such as `/my-skill`, are confirmed.
- After `/clear` the hub no longer follows that session. Use Start again.
- A text that starts with `!` is refused: Claude Code would run it as a shell command.

**Look and stop:**

```fish
taskhub status            # all hubs: running or not, and which one needs you
taskhub --hub work down   # stops the server, the agents keep running
```

To stop the agents too, close their sessions, on the page before `down` or in agterm.

## Settings

The button beside Autopilot, or `:settings`, opens the settings of the hub. They are the keys of `config.toml`, which the [README](../README.md#config) explains. **Save and restart the hub**, or Cmd+Enter, writes them to the file and starts the server again. The page then loads again by itself.

- Agents go on while the server starts again. A router or agent that runs already keeps its old command, environment and account.
- Only the values that you change are written. Comments and the other hubs in the file stay as they are.
- If a value is wrong, nothing is saved, and the reason stands above the buttons.
- An empty field means the default, which it shows in gray.
- A command is written as in a shell: a word with spaces stands in quotes. Variables and `$(…)` have no meaning there.
- Root, window and port are only shown, because the hub moves with them: see [Change, move or delete a hub](../README.md#change-move-or-delete-a-hub).
- The page cannot change a file with inline tables, such as `env = { A = "1" }`. It says so, and leaves the file as it is.
