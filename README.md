# taskhub

taskhub is a small local web app inside the [agterm](https://agterm.com) terminal. You write what should be done, answer questions and read results. taskhub finds the project, starts Claude Code in a session of its own for each task, and shows how far it is.

You can have several hubs, for example one for work and one for personal projects. Each has its own agterm window, projects folder, database and page.

It is based on the article agterm-hub: работа с задачами, а не с агентами (in Russian). The code of agterm-hub is not published. taskhub is an independent implementation, written from the article.

To see the page with sample data, without a config, agterm or Claude: `make demo`.

- [What it needs](#what-it-needs)
- [Install](#install)
- [Config](#config)
- [First start](#first-start)
- [Daily use](#daily-use)
- [What is separate, and what is not](#what-is-separate-and-what-is-not)
- [Change, move or delete a hub](#change-move-or-delete-a-hub)
- [Where the data is](#where-the-data-is)
- [When something fails](#when-something-fails)

## What it needs

taskhub runs only on macOS: it controls the agterm app, and it uses macOS system calls to check processes.

| Program | Tested version |
|---|---|
| macOS | 27.2 |
| agterm, in Live sessions mode, with its command line tool `agtermctl` | 0.49.1 |
| Claude Code, logged in | 2.1.358 |
| fish as login shell | 4.9.3 |
| Go, only to build | 1.27.3, the oldest that works |
| `gh`, logged in, only to follow pull requests | 2.106.0 |

- Other versions and other modes of agterm were not tested.
- agterm installs `agtermctl` with **Help > Install Command Line Tool…**. `agtermctl restore mode` shows the mode.
- `claude` must be in the `PATH` of a new agterm session, and `agtermctl` in the `PATH` of the terminal in which you start a hub.

## Install

In the folder of this repository:

```fish
mkdir -p ~/.local/bin
go build -o ~/.local/bin/taskhub ./cmd/taskhub
fish_add_path ~/.local/bin
```

Keep the program at one place: running agents call it by its full path. The path may not contain a quote, `$`, a backtick, a backslash or `*`.

For a new version, stop each hub with `taskhub --hub NAME down`, build again, then run `taskhub up --all`.

- A new version can upgrade the database of a hub when it opens it. Your tasks and conversations stay, but an older taskhub refuses the upgraded database. If you may want to go back, copy `~/.local/share/taskhub` after `down` and before you build.
- An agent that runs already does not learn new commands, such as `review`. Agents that start after the update know them.

## Config

The config is `~/.config/taskhub/config.toml`. Create the folder with `mkdir -p ~/.config/taskhub`. This is a complete config for two hubs:

```toml
[hubs.work]
title = "Work"
root = "~/sources/work"
window = "work"
port = 7801
github_user = "octocat-work"

[hubs.personal]
title = "Personal"
root = "~/sources/personal"
window = "personal"
port = 7802
github_user = "octocat"
```

`work` and `personal` are the names for `--hub`. A name may have only `a-z`, `0-9` and `-`.

| Key | Meaning | Default |
|---|---|---|
| `title` | Name on the page | required |
| `root` | Folder with the projects. It must exist. It and the root of another hub, or taskhub's data folder `~/.local/share/taskhub`, must not contain each other. So your home folder cannot be a root | required |
| `window` | Name of the agterm window, created if missing. Each hub has its own | required |
| `port` | Local port of the page. Each hub has its own | required |
| `scan_depth` | How many folders deep to look for projects | `1` |
| `close_after_hours` | Hours after which the session of a done task closes by itself, see [Daily use](#daily-use). `0` means never, except for a session that you never opened and that has no second agent, and for a review whose pull request was merged | `24` |
| `exclude` | Folders to leave out, relative to `root` | none |
| `router.command` | Command of the router. Only `--model` and `--effort` may follow the program | `["claude", "--model", "opus", "--effort", "low"]` |
| `agent.command` | Command of the agent of a task, with any options | `["claude"]` |
| `agent.second` | Command of a second agent in the right pane | none |
| `github_user` | GitHub account for the hub, its agents and the second agent. `gh` must be logged in to it: `gh auth status` shows the accounts, `gh auth login` adds one. The hub never uses the active account of `gh` instead. Two hubs may name the same account | required |
| `review_skill` | Skill for **Start review** in the Inbox, such as `pr` or `review:pr`, without a slash. The agents of the hub must have it. It decides how to review, also whether to run tests | none: a prepared text, which takes test results from the CI |
| `brainstorm_skill`, `plan_skill`, `peer_chat_skill`, `peer_review_skill` | Skills for the options in the form of a new task, the last one for **Final review**, written like `review_skill` | none: a plain instruction |
| `env` | Extra environment of the router and the agents. Not `HOME`, `TASKHUB_*` or `AGTERM_*` | none |
| `projects` | `workspace` (in agterm, default `projects`) and `description` (for the router) of a project | none |

- A project is a folder with a `.git` folder in it. Linked worktrees and submodules are not projects, and links to other folders are not followed.
- An unknown key is an error. [config.example.toml](config.example.toml) shows how to write the optional keys.
- After a change, run `down` and `up` for the hub. A router or agent that runs already keeps its old command and environment, see [Change, move or delete a hub](#change-move-or-delete-a-hub).
- `taskhub --help` shows the commands, and `taskhub up --help` those of `up`.

## First start

1. Write the config, and check it. This starts nothing:

   ```fish
   taskhub status
   ```

2. Run `claude` once in the root of each hub and in each project, answer Yes to the question whether you trust the folder, and leave with `/exit`. Do the same later for each new project.

   ```fish
   cd ~/sources/work; claude
   cd ~/sources/work/backend; claude
   ```

   If `env` of the hub sets `CLAUDE_CONFIG_DIR`, set it here too.

3. Start agterm, and in it:

   ```fish
   taskhub --hub work up
   taskhub --hub personal up
   ```

`up` creates the window, starts the server and the router, and opens the page. It brings the window to the front and takes the keyboard focus. You can repeat it at any time: it adds only what is missing.

**Start with agterm.** Add this line to `~/.config/agterm/hooks.conf`, then run `agtermctl hooks reload`. It works from the next start of agterm on.

```
on app.launched PATH="/opt/homebrew/bin:$PATH" "$HOME/.local/bin/taskhub" up --all
```

**Keys.** Add these lines to `~/.config/agterm/keymap.conf`, then run `agtermctl keymap reload`. Choose keys that you do not use yet.

```
command "Work hub" ctrl+a>w PATH="/opt/homebrew/bin:$PATH" "$HOME/.local/bin/taskhub" --hub work up
command "Personal hub" ctrl+a>p PATH="/opt/homebrew/bin:$PATH" "$HOME/.local/bin/taskhub" --hub personal up
```

agterm can run these lines with a shorter `PATH` than your shell. The folder before `:$PATH` must be the one with `agtermctl`: `command -s agtermctl` shows it.

## Keyboard

The whole page works without a mouse. `?` shows all keys. While a text box has the focus, all keys type; Tab leaves it.

| Key | What it does |
|---|---|
| `j` `k` or ↓ ↑ | Move through the rows of the list, the answers of a question, the paragraphs of a document or the lines of changes. Where there is nothing to choose, they scroll |
| `l` or → or Enter | Open the row with the cursor. A pull request without a task opens its changes |
| `h` or ← | Back to the list. The task stays open |
| `]` `[` | Open the next or previous task of the list, as the filters and the search show it. In changes: the next or previous file |
| `gg` `G`, Ctrl+D Ctrl+U | Start and end, half a page down and up |
| `i` | Text box |
| `/` or Ctrl+F | Search. Enter goes to the first row found |
| Space, then a letter | `t` Tasks, `d` Done, `p` PRs, `i` Inbox, `c` Chat, `s` Stats, `n` new task, `u` next that needs you, `o` open the session, `r` read the document or the changes, `y` copy the link. After half a second a popup shows them |
| `:` | Commands: what the buttons do for the row with the cursor, the open task, document or changes. Type a part of the name, then Enter |
| Esc | Close what is in front |
| Tab, Shift+Tab | Next, previous button or link |

- On an answer Enter picks it, and a second Enter sends it. In a document Enter only picks: `:send` sends all answers and notes.
- In changes Enter writes a note on the line. `v` marks a line first: the note is then for all lines from there.
- Letters count by their place on a US keyboard, so they also work with another layout, such as a Cyrillic one.
- Moving through the answers keeps the question from autopilot. A key that only leaves the question does not.
- `:` and Enter alone do nothing: type or choose a command first.

## Daily use

**New task.** Write it in the box at the bottom. Enter sends, Shift+Enter starts a new line, and an image can be pasted. The router, a Claude session under the page, chooses the project and prepares a form. You need not name the project if the text makes it clear.

**Check and submit it.** The form opens on the right side. No task and no session exist until you submit it.

- You can change the project, the title and the description. The description starts with your words, unchanged. Below them the router says the same in more detail, with open points as questions.
- **Brainstorm first**, **Write a plan first** and **Final review** add these steps to the first text of the agent, in this order. They use the skills in `brainstorm_skill`, `plan_skill` and `peer_review_skill`. Without one, the agent gets a plain instruction.
- **Peer chat** tells the agent to talk with another agent while it analyzes, plans and implements, with the skill in `peer_chat_skill`. If no other agent is available, it goes on alone and says so in the result.
- **Final review** repeats until no real problem is left. If its skill is not available, another agent reviews the changes, and the result says so. A task that changes no files gets no review.
- The agent gets the title, your description and the steps, exactly as you submit them. Images of your message go along.
- If you are typing, reading a document or answering a question when the form comes, it waits at the top of the list and counts under "Needs you". Esc closes an open form, and it stays there too.
- Your changes are saved while you type. If two pages change the same form, the last change counts.
- **Discard** drops the form. Your message stays in Chat.
- Autopilot never submits a form. Submitting does not allow a push or a merge.
- **Start review** and **Start task** in the Inbox start at once, without a form.

**A task that an agent proposes.** The agent of a task can propose a new one: a part of its work, work for another project of the hub, an optional fix, or something for later. It comes as the same form, and nothing starts until you submit it.

- Chat shows the proposal with its text and the links "open the form" and "discard it". The form also waits at the top of the list, and says which task it comes from.
- It opens by itself only if no task and no changes of a pull request are open, and you are not typing.
- The agent does not wait for you. If its task is still running when you decide, it gets a note with its next step: submitted, with the number of the new task, or discarded. The note never wakes it. Otherwise the decision is only in the conversation of its task.
- Something for the backlog is an ordinary form: leave it in the list until you want it, or discard it.
- Sessions that an older version has started do not know the command.

**Follow a task.** The list shows the stage, the steps and the estimated time. Click a task for its conversation. A text that you write there goes to its agent, also while it works or after the task is finished.

**Reviews in the list.** A task that you started with **Start review** in the Inbox has the mark "Review", also one from before this version. As soon as there is one, the lists Tasks and Done have a choice: all tasks, only reviews, or no reviews. The page remembers it after a reload. New tasks to submit are always shown. The button "need you" at the top sets it back to all tasks, so that you see every task that it counts.

**Check.** When an agent finishes, its task waits in the list as "Check: completed", "Check: failed" or "Check: answered", and counts under "Needs you". Read the result, then click **Done** to move it to the tab Done. If something is missing, write it to the task: the agent goes on, and the task comes back to you with the next result. Autopilot never confirms a result. The session stays open until you click Done.

**Done, but not in use yet.** A finished task shows what is left:

- **Not merged**: the main branch lacks commits of its branch. The task stays in the list, also after a day, until they are merged.
- **Merged, not pushed**: the work is only in your local main branch. A repository without a main branch on `origin` never shows this.
- **Session open**: the session of the agent is still there after you clicked Done.
- **Worktree kept**: the hub did not remove a worktree of the task. The task stays in the list and says why.

The agent names its branch with the result, and is told to ask you before that what happens with an unmerged one. The hub checks the branch with git every 15 seconds while the page is open, and reads `origin` as you fetched it last. A pull request of the task that was merged on GitHub counts as merged and pushed. The hub cannot see whether something is installed or deployed: the agent is told to write that in the result, after "To use it:". Tasks that were finished before this version have no label for their branch.

**Worktrees.** The hub notes which worktrees the agent of a task makes with `git worktree add` or the tool EnterWorktree, and an agent can name one that the hub missed. After you clicked Done, the hub checks them every minute while the page is open, and removes one if all of this is true:

- No other task that has used it is open, and no session of its tasks is left.
- No pull request of its tasks is open.
- Its work is in the main branch, also after a squash merge, or in a pull request of the task that was merged into the default branch. A worktree in which nothing was committed, such as for a review, needs no merge.
- No other worktree is inside it.
- It has no changes that are not committed, and no new files. Files that git ignores, such as `bin/` or `.env`, are deleted with it.

With the worktree goes its local branch, if its changes are in the main branch or in that pull request. The hub never deletes the main branch, or anything on `origin`. It does not touch worktrees that no task has made or named, and those from before this version. To find a squash merge without a pull request of the task, it needs git 2.38 or later.

**Use a skill.** Type `/` in the box of a task. The list shows the skills that its agent has: yours, those of your plugins and those of the project. Keep typing to search, ↑ and ↓ move, Enter or Tab takes the name, and Esc closes the list. Add what the skill needs, and send it.

- The hub asks Claude Code for the list each time you type `/`, without a prompt to a model. If that fails, the box says so, and a name that you type yourself still works.
- Commands that are built into Claude Code are not in the list, see "Good to know".
- There is no list for a new task, and none while a question is open.

**Answer.** "Needs you" at the top counts what waits for you:

- a question of an agent: click an answer (or press Option+1 to 9 and then Enter, or see [Keyboard](#keyboard)), or write your own
- a document to review, see below
- a permission that Claude Code asks for
- an approval that you wrote in Chat, such as "push it": the agent gets it only after your click under the task
- a finished task to check, see above

**A task that waits.** An agent can wait for something other than you, such as a build or a check tomorrow. The task then shows "Waiting" and what it waits for. You need to do nothing.

- If the agent gave a time, the task shows it, as in "Until tomorrow 09:00". Until then the task does not ask for your attention. Then the hub wakes the agent: it checks, and goes on, finishes, asks you or waits again.
- If it gave no time, the task stays quiet as long as something of the agent runs in the background. Otherwise the hub finds out what the stop means, and asks you if that is not clear.
- You can write to the task at any time. To change the time, tell the agent.
- The session must stay open: the hub cannot wake an agent whose session is closed. If the agent does not wake up, the task asks you.

**Review a document.** An agent can ask you about a plan, a diff or a draft. The task then has a card "Needs your review" with the button Open document.

- The document covers the page. Click a paragraph or a line to write a note, or "Whole file" at the top for a note on all of it. With the keyboard: `j` and `k` move, Enter writes a note, Tab or Cmd+Enter keeps it, and Esc goes back to the task. While you write a note, Esc cancels what you typed.
- The agent can also ask about certain lines. Such a question is a card below them: pick an answer, click it again to take it back, or write your own. The card in the task says how many you have answered. You can send with questions still open; the agent is told which ones. Autopilot answers a document only if each question in it has a recommended answer.
- Send notes, or Send answers if the document has questions, sends only what you wrote in the document. To add an answer, go back to the task: the notes go with every answer that you give there, with one that you pick, your own text, or an approval from Chat. The agent gets them in one message, with the line numbers.
- The notes stay when you go back to the task or load the page again. After the first note autopilot does not answer this question any more, also if you delete the note.
- The document can be open in two pages: the hub keeps the notes of both. If both change the same note, it gets both texts, and the page says so. If the hub cannot save your notes, the page says so too: they are then only in that page.
- A question can end without your answer, for example because the agent asks a new one or its session ends. The conversation then says how many notes "were not sent with an answer". Open the document there and click "Put the notes into the text box" to send them as a text.
- The hub shows a copy from the moment of the question. The file must be text in UTF-8 of at most 512 KB.
- The agents are told to use this instead of webrev or revdiff. If one opens webrev itself, the hub shows its document in the same way, with the answers "Submit the review" and "Cancel the review". Your notes, and words in the text box, go to webrev. You can also answer in the session: the card then goes away. The card waits while the task has another question for you.
- revdiff is only in the session: click Open session.

**Read a file.** If an agent or the router names a file in backticks or in a link, and the file exists, its name is a link. A click opens the file in an agterm panel over the page, at the line if the name has one, as in `src/list.go:42`.

- Only files inside the hub's root open. A relative name starts in the folder of the task's project, and in Chat in the root. The agents are told to give the full path for a file in a worktree; if one does not, you see the file of the project folder, which can differ.
- Markdown is shown rendered, from its start. Pictures and PDFs open too. agterm decides by the name which other files it shows: not HTML, SVG or `go.mod`, for example. The page then says "Agterm cannot show this file".
- Close the open file before you open another one.

**On a phone** the page shows one view at a time: the list with the box below it, Chat, Stats, or a task, which you close with ×. When nothing is open, the last working day takes the place of the list. The overview of the last 24 hours needs a wider screen.

**Chat** has what you wrote to the hub, and the router's answers. Ask there about your tasks. The router cannot run a skill: a text such as `/pr 12` becomes the form of a new task, whose agent runs it.

**Autopilot**, for one task or for all, gives the recommended answer after 10 seconds, unless you take over or write to the agent, on the page or in its terminal. If you write before the agent has the answer of autopilot, that answer is withdrawn and the question is open again. It does not answer permission requests or questions without a recommended answer. The agents are told to ask for push, merge and publishing without one.

**Pull requests.** The tab PRs shows the open pull requests that your tasks created on github.com, and for a day those that were merged or closed. A task shows its own at the top. After them come your other open pull requests in the repositories of the hub's projects, without a task. They come from the check of the Inbox: those among the 500 open ones of these repositories that changed last, or that are assigned to you.

- The hub notices `gh pr create` in a task's session. If an agent creates one in another way, it reports the address.
- You see the checks, conflicts, the review and the comments. The hub asks GitHub every 2 minutes while the page is open, and when you click Refresh.
- **Resolve conflicts**, **Address comments** and **Fix checks** send a prepared text to the agent of the task, also if the task is finished. The click allows the agent to push normal commits to the branch of that pull request. It must still ask before it force-pushes, merges or writes on GitHub.
- **The agent follows its pull request.** Every 2 minutes, also while the page is closed, the hub tells the agent of a task about new commits, comments and reviews in the pull request that it created, or that it reviews after **Start review**. The agent then reads them on GitHub.
  - In your own pull request it prepares local fixes for clear mistakes and proposes answers. It must ask you before it works on somebody's opinion, pushes, or writes on GitHub.
  - In a review it checks the changes and tells you what is left. New commits and comments count as soon as you have written a review or a comment there. A change of the checks from failed to passed, or back, always counts.
  - When the pull request of a review is merged, the hub marks the task as done and closes its session, also if you have opened it or `close_after_hours` is `0`. With a second agent, the session closes an hour after that, or after you last had it open. Then its worktree goes as usual. It waits while the agent works, a text of yours waits, or you have the session open. A question of the agent that is still open is closed. A task that has an open pull request of its own goes on.
  - Commits, comments and reviews from the account of `github_user` do not count: your agents use it too. From bots only reviews and comments at lines count.
  - Nothing happens after you clicked **Done**, or while the task has no session. If you go on with the task, the agent hears what it has missed.
  - **Follow PR** at the top of a task switches this off for that task.
  - A review that you started in another way than with **Start review** or `start-review` is not followed.
- The name of a pull request, such as `shop#12`, is a link to it. agterm asks, and then opens it in the browser of the device that shows the page. **Copy link** copies its address. **Mark ready** changes that on GitHub at once, **Make draft** after a question. The new status shows as soon as GitHub has accepted it.
- **Description** shows what the author wrote about the pull request in its place, in the tabs PRs and Inbox and at the top of a task. The hub asks GitHub for it at each click.
- The number of open review comments counts the first 100 threads. One without a task shows no comments.

**Inbox.** The tab Inbox lists open pull requests, issues and discussions on github.com that wait for you: your review is requested, also through a team, the item is assigned to you, or somebody mentions you.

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
- **Revdiff** shows the changes of a pull request in the program `revdiff`, over the page in agterm. Write notes there and quit. The hub lists them and asks. After `y` they go to GitHub as one review with comments, from the account of `github_user`. It neither approves nor asks for changes. A note at a line that GitHub does not show in its diff goes into the text of the review. Notes that you did not send are there again the next time. Your clone keeps its files and branches: only commits are fetched.
- **Approve…** reads how the pull request is now, shows its last commit, checks and conflicts, and asks. Then it approves exactly that commit, from the account of `github_user`. No agent takes part.
- A pull request shows its CI (passed, failed or running, for all checks of the last commit) and how it is: changes requested, draft, conflict, in the merge queue, approved, or pending review. These words also work in the search. If GitHub does not answer in time for some, they have no status until the next check.
- **Merge…** reads how the pull request is now and asks. You choose a merge method that the repository allows; your last one there comes first. Then GitHub merges exactly the commit that you saw, from the account of `github_user`. If it cannot be merged, the page says why. Checks that fail but are not required do not stop it.
- While checks run that the merge waits for, **Merge…** offers auto-merge, if the repository allows it. GitHub then merges without another question as soon as the rules are met, which can include later commits. To take it back, use the page of the pull request on GitHub.
- If the base branch has a merge queue, **Merge…** adds the pull request to the queue, at exactly the commit that you saw. The queue has its own merge method, so you choose none. While checks run that it waits for, auto-merge adds it to the queue later. While a pull request is in the queue, **In merge queue…** takes the place of **Merge…**. It asks whether to take the pull request out. The tab PRs and the page of a task have this button too.
- The name of an item is a link to it, and **Copy link** copies the address of a pull request, as in the tab PRs.
- **Other PRs** lists the other open pull requests among the 500 of the same repositories that changed last. They do not count in the number on the tab.
- **Mark ready** changes that on GitHub at once, **Make draft** after a question. The new status shows as soon as GitHub has accepted it.
- **Hide** removes an item until something changes in it on GitHub. An item that no longer waits disappears by itself.
- Your own pull requests are never in the Inbox. They are in the tab PRs.
- The hub asks GitHub as for the pull requests, with the account of `github_user`, and reads the last 100 items for each reason.

**Stats.** The tab Stats shows the last day on which a task was finished: how many were done, the hours of work, what ran at the same time, the stages that took the time, and how much code changed. When nothing is open, the tab Tasks shows it too.

- Time in which a task waited for you, or was closed, is not work. Click a bar to open its task.
- The code is what everyone committed on that day to the main branch of the projects that had work, without merge commits. taskhub reads the local branch and the one of `origin` as you fetched it last.
- Tasks without a result are not in the numbers, also those whose session was closed.

**Buttons of a task.** Open session shows its terminal, Stop interrupts the agent, Close session ends it, and Start again continues a task whose session was closed: the new agent gets your waiting text or, if there is none, a note of the hub to read the conversation of the task and go on. A finished task closes its session by itself after you clicked Done, if you never opened it and it has no second agent.

**Old sessions of done tasks** close by themselves too, 24 hours after you clicked Done, or after you last had the session open or its agent last worked, if that is later. `close_after_hours` in the config changes the time. The task, its result and its conversation stay on the page. If you write to it again, a new agent starts, which can read that conversation. A session stays open while:

- a pull request of the task is open, or its branch is not merged,
- a text or a question of the task is open,
- an agent reports work, or something runs or may run in the background, such as after you interrupted the agent,
- you have it open, or it has a terminal that the hub did not open.

A right-click on a task in the list shows the same buttons in a menu, without opening the task. A task without buttons, such as a finished one whose session is closed, has no such menu.

**A second agent** does not report to the hub, but the hub reads the questions on its screen, such as a permission for a command, and shows each one after a few seconds. Your click presses the key of that answer, if the question is still on the screen. Autopilot never answers these. Checked with Codex and Claude Code.

- If a part of the question is not on the screen, or if it has no numbered answers or allows several, the hub only shows it. Open the session to answer.
- A question for which you must type your own words is answered in the session too.

**Good to know:**

- taskhub pastes your text into Claude's input line when the agent is idle. It waits while there is a dialog. If other text is in the input line and stays the same for 30 seconds, the hub presses Ctrl-S there: Claude Code sets the text aside, and puts it back after your message. It keeps only one such text, so the hub leaves the input line alone if one is set aside already. It also leaves a shell command that starts with `!`, and a text with a word that starts with `/`, `@` or `:`. While a text for the router waits for a reason like this, Chat says so at the top and its tab is marked. A key that you press in that terminal at the same moment can still mix with the text. The hub then shows "May not have been read" instead of sending it again.
- Commands that are built into Claude Code, such as `/compact` and `/clear`, end with "May not have been read" when the hub pastes them into the idle agent, because Claude Code does not confirm them. Open session and look whether the command had its effect. One that you send while the agent works can reach it as text: then it is not run, although the hub shows it as read. Your own skills, such as `/my-skill`, are confirmed.
- After `/clear` the hub no longer follows that session. Use Start again.
- A text that starts with `!` is refused: Claude Code would run it as a shell command.

**Look and stop:**

```fish
taskhub status            # all hubs: running or not, and which one needs you
taskhub --hub work down   # stops the server, the agents keep running
```

To stop the agents too, close their sessions, on the page before `down` or in agterm.

## What is separate, and what is not

Separate for each hub:

- the server, agterm window, projects folder, database, page and router
- the environment of its agents, if you set `env`, for example another `GH_CONFIG_DIR`
- the GitHub account, by `github_user`, unless you name the same one twice. The hub gives its agents the token of that account as `GH_TOKEN`. It is for `gh`, and for `git` over HTTPS if `gh` is its credential helper. `git` over SSH uses your SSH keys as before
- what an agent hears from taskhub: only about tasks of its own hub

taskhub checks this:

- It does not start with a config in which two hubs share a window, a port or a part of their roots.
- A hub keeps its window and root, also after `down` and after a change of the config, until you move it or delete the window. No other hub can take them before.
- The router can read only the hub's root, and cannot change files. It does not load your Claude settings, hooks and MCP servers.
- The page answers only on this Mac (`127.0.0.1`), and refuses requests from other web pages. The iPhone app of agterm reaches it through its own ssh connection.

**This is not a sandbox.** The agents run as your user, with your Claude settings:

- They can read each file that you can read, the projects and the database of the other hub included.
- They can send requests to the page of the other hub.
- All hubs use the same Claude login and other accounts, unless you separate them with `env`. An agent can still ask `gh` for the token of another account that is logged in.

If an agent must not be able to reach some data, use another macOS user or another machine.

## Change, move or delete a hub

**Title, project settings, commands, `env`, `github_user`:** change the config, then `down` and `up`. This restarts only the server. A router, agent or second agent that runs already keeps its old command and environment, and so its old accounts; only new ones get the change. For another account:

1. Finish the open tasks, or close their sessions on the page.
2. `taskhub --hub work down`
3. In agterm, close the sessions of the router and of all agents of the hub that are left, second agents too.
4. Change the config, then `taskhub --hub work up`.

**A config without `github_user`,** from an earlier version, is refused: add it for each hub before you start the new version.

**Port:** close the page in the hub's window with Cmd-W, change the config, then `down` and `up`.

**Name of the window:** give it the same new name in agterm and in the config, then `down` and `up`.

**Name of the hub:** cannot be changed. A new name is a new, empty hub.

**Another root or another window:**

1. Finish the open tasks, or close their sessions on the page. No text may wait or be marked "May not have been read", in finished tasks either: it would open its task again.
2. `taskhub --hub work down`
3. Change the config.
4. Close all sessions in the hub's old window, your own ones too, or delete the window.
5. `taskhub --hub work up --rebind`

If `--rebind` is refused because a task is open or a text waits, put the old values back into the config, run `up`, finish what is left, and start again with step 2.

Finished tasks stay on the page, but you can continue one only if its project is still at the same path inside the root. taskhub compares only the path: check that the same repository is there.

**Swap the windows or roots of two hubs A and B:** move three times with the steps above. First move A to a third window or root, then B to the old place of A, then A to the old place of B.

**Delete a hub**, with all its tasks and images:

1. `taskhub --hub work down`. Go on only if it reports no error.
2. Look at the hub's window in agterm: it must be the right one, without terminals of your own that you still need. Then delete it, which ends its agents. agterm keeps at least one window, so open another one first if it is the last.
3. Copy `~/.local/share/taskhub/work` to another place if you may need the tasks again. Then `rm -r ~/.local/share/taskhub/work`.
4. Remove the hub from the config.

Your projects stay as they are, and so do Claude Code's own logs of the conversations.

## Where the data is

| Path | Content |
|---|---|
| `~/.config/taskhub/config.toml` | The config of all hubs |
| `~/.local/share/taskhub/HUB/hub.db`, with `hub.db-wal` and `hub.db-shm` | Tasks and conversations, with the documents to review and your notes (SQLite) |
| `~/.local/share/taskhub/HUB/images/` | Images from you and the agents |
| `~/.local/share/taskhub/HUB/server.log` | Errors of the server |
| `~/.local/share/taskhub/HUB/hook.log` | Errors of the hooks that Claude Code runs |

The other files there are written again by taskhub. Do not delete `binding.json`: with it, taskhub knows which window and root the hub uses. taskhub does not change your Claude settings, except when you choose to save a permission for a repository: Claude Code then writes it to `.claude/settings.local.json` there.

## When something fails

| What you see | What to do |
|---|---|
| `"agtermctl": executable file not found` | Put its folder into `PATH`. In `hooks.conf` and `keymap.conf`, set `PATH` in the line, see [First start](#first-start) |
| `read the windows of agterm, which must be running` | Start agterm. The rest of the line has the exact reason |
| The page is gone | `taskhub --hub NAME up` |
| Chat says that the router has not started | Run `claude` in the root of the hub in another terminal and answer the trust question. The hub then tries again by itself |
| A new task becomes "Session closed" after a minute | Open session, answer the trust question, then Start again. If your text is marked "May not have been read", click Resend |
| A text waits because the input line is not empty | Usually it goes after about 30 seconds by itself. If the page says that the hub could not set the text aside, or that a dialog is open, open the session, and send or delete the text there, or close the dialog. Your text can take about 10 more seconds |
| "May not have been read" | Open session and look. If the text is in the conversation, or a command had its effect, click "It arrived". If it is only in the input line, it was not sent: press Return there once, look again, then click "It arrived". Otherwise delete what is left of it in the input line and click Resend. Later texts wait for your decision |
| "The agent is not listening" | Open session and write something to the agent there |
| `port … is used by …` | Stop the other program, or choose another port |
| `the hub … still uses …` | Another hub had this window or root before. Move that hub first, as the message says |
| `GitHub account … no oauth token found` | Run `gh auth login` for the account in `github_user`, or correct the name. Until then no agent starts, so that none works with another account |
| You deleted the hub's window | `down`, then `up`. The sessions are lost. Use Start again for each open task. Until `up`, another hub can take the window's name and the root |
| The Mac was restarted | `taskhub up --all`, then Start again for each task marked "Session closed" |
| Something else | Read `server.log` and `hook.log`, then `down` and `up`. Tasks and texts are in the database, and nothing is sent twice without your click |

For the development of taskhub see [CLAUDE.md](CLAUDE.md), and [docs/checks.md](docs/checks.md) for what was checked with the real agterm and Claude Code.
