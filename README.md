# taskhub

taskhub is a small local web app inside the [agterm](https://agterm.com) terminal. You write what should be done, answer questions and read results. taskhub finds the project, starts Claude Code in a session of its own for each task, and shows how far it is.

You can have several hubs, for example one for work and one for personal projects. Each has its own agterm window, projects folder, database and page.

It is based on the article «agterm-hub: работа с задачами, а не с агентами» (in Russian). The code of agterm-hub is [on GitHub](https://github.com/umputun/agterm-hub), under the MIT license. taskhub is an independent implementation, written from the article.

Which one to choose: taskhub has several separate hubs, with a GitHub account for each. On its page you review and merge pull requests, and it removes the worktrees of finished tasks after their work is merged. agterm-hub is the project of the author of agterm. It also has a list of your GitLab issues, several chats, and prompts that you can replace with your own.

![The page of taskhub with sample data](docs/taskhub.png)

To see this page with its sample data, without a config, agterm or Claude: `make demo`.

From the request to the result, in one minute. The agents in these recordings follow a script, and waiting times are cut:

![You describe a problem, submit the task, answer a question in the plan of the agent, add a note, and check the result](docs/demo/main.gif)

<details>
<summary>An agent proposes a follow-up task, and you decide when it starts</summary>

![The proposal of an agent waits in the list until you submit it](docs/demo/follow-up.gif)

</details>

<details>
<summary>Review a pull request on the page</summary>

![You open a pull request from the Inbox, read its changes and write a note on a line](docs/demo/review.gif)

</details>

- [What it needs](#what-it-needs)
- [Install](#install)
- [Config](#config)
- [First start](#first-start)
- [Daily use](#daily-use)
- [What is separate, and what is not](#what-is-separate-and-what-is-not)
- [Change, move or delete a hub](#change-move-or-delete-a-hub)
- [Where the data is](#where-the-data-is)
- [When something fails](#when-something-fails)
- [Development](#development)
- [License](#license)

## What it needs

taskhub runs only on macOS: it controls the agterm app, and it uses macOS system calls to check processes.

| Program | Tested version |
|---|---|
| macOS | 27.2 |
| agterm, in Live sessions mode, with its command line tool `agtermctl` | 0.49.1 |
| Claude Code, logged in | 2.1.358 |
| fish as login shell | 4.9.3 |
| Go, only to build from source | 1.27.3, the oldest that works |
| `gh`, logged in | 2.106.0 |
| `git`. To find a squash merge it needs 2.38 or later | 2.56.0 |
| [revdiff](https://github.com/umputun/revdiff), only for the button **Revdiff** | 1.15.0 |

- Other versions and other modes of agterm were not tested.
- agterm installs `agtermctl` with **Help > Install Command Line Tool…**. `agtermctl restore mode` shows the mode.
- `claude` must be in the `PATH` of a new agterm session, and `agtermctl` in the `PATH` of the terminal in which you start a hub.

## Install

```fish
brew install asphodel-labs/tap/taskhub
```

Or build it from source:

```fish
git clone https://github.com/asphodel-labs/taskhub.git
cd taskhub
mkdir -p ~/.local/bin
go build -o ~/.local/bin/taskhub ./cmd/taskhub
fish_add_path ~/.local/bin
```

Without a clone: `go install github.com/asphodel-labs/taskhub/cmd/taskhub@latest`. This puts it into `~/go/bin`, unless Go is set up differently.

Keep the program at one place: running agents call it by its full path. The path may not contain a quote, `$`, a backtick, a backslash or `*`.

For a new version, stop each hub with `taskhub --hub NAME down`, run `brew upgrade taskhub` or build again, then run `taskhub up --all`.

- A new version can upgrade the database of a hub when it opens it. Your tasks and conversations stay, but an older taskhub refuses the upgraded database. If you may want to go back, copy `~/.local/share/taskhub` after `down` and before you update.
- An agent that runs already does not learn new commands, such as `review`. Agents that start after the update know them.

## Config

The config is `~/.config/taskhub/config.toml`. Start with the sample, [config.example.toml](config.example.toml), which has every key. After an installation with Homebrew:

```fish
mkdir -p ~/.config/taskhub
cp -i (brew --caskroom)/taskhub/*/config.example.toml ~/.config/taskhub/config.toml
```

In a clone, copy `config.example.toml` from there instead.

This is a complete config for two hubs:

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
| `theme` | Colors of the page: the name of a theme from `agtermctl theme list`, such as `"TokyoNight"`. It does not change the terminals. Colors that are hard to read on the background of the theme are changed until they can be read | the theme that agterm uses |
| `workspace` | Name of the agterm workspace in which the hub opens new sessions of tasks, created if missing. The router stays in the workspace `taskhub` | `projects` |
| `scan_depth` | How many folders deep to look for projects | `1` |
| `close_after_hours` | Hours after which the session of a done task closes by itself, see [docs/usage.md](docs/usage.md). `0` means never, except for a session that you never opened and that has no second agent, and for a review whose pull request was merged. A task that waits for a session can close one earlier, see `max_sessions` | `24` |
| `max_sessions` | How many sessions of tasks the hub has open at once, at least 1. More tasks wait, and sessions of done tasks close earlier, also if `close_after_hours` is `0`, see [docs/usage.md](docs/usage.md). A second agent does not count extra. macOS allows 511 terminals by default (`sysctl kern.tty.ptmx_max`); on one Mac each pane used 2, so a task with a second agent used 4 | `25` |
| `exclude` | Folders to leave out, relative to `root` | none |
| `router.command` | Command of the router. Only `--model` and `--effort` may follow the program | `["claude", "--model", "opus", "--effort", "low"]` |
| `agent.command` | Command of the agent of a task, with any options | `["claude"]` |
| `agent.second` | Command of a second agent in the right pane, for tasks with **Peer chat** | none |
| `github_user` | GitHub account for the hub, its agents and the second agent. `gh` must be logged in to it: `gh auth status` shows the accounts, `gh auth login` adds one. The hub never uses the active account of `gh` instead. Two hubs may name the same account | required |
| `review_skill` | Skill for **Start review** in the Inbox, such as `pr` or `review:pr`, without a slash. The agents of the hub must have it. It decides how to review, also whether to run tests | none: a prepared text, which takes test results from the CI |
| `brainstorm_skill`, `plan_skill`, `peer_chat_skill`, `peer_review_skill` | Skills for the options in the form of a new task, the last one for **Final review**, written like `review_skill` | none: a plain instruction |
| `env` | Extra environment of the router and the agents. Not `HOME`, `TASKHUB_*` or `AGTERM_*` | none |
| `projects` | `workspace` (in agterm, instead of the one of the hub) and `description` (for the router) of a project | none |

- A project is a folder with a `.git` folder in it. Linked worktrees and submodules are not projects, and links to other folders are not followed.
- An unknown key is an error.
- You can change most keys on the page too, with the button for the settings beside Autopilot: see [docs/usage.md](docs/usage.md#settings).
- After a change in the file, run `down` and `up` for the hub. A router or agent that runs already keeps its old command and environment, see [Change, move or delete a hub](#change-move-or-delete-a-hub).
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
on app.launched PATH="/opt/homebrew/bin:$PATH" taskhub up --all
```

**Keys.** Add these lines to `~/.config/agterm/keymap.conf`, then run `agtermctl keymap reload`. Choose keys that you do not use yet.

```
command "Work hub" ctrl+a>w PATH="/opt/homebrew/bin:$PATH" taskhub --hub work up
command "Personal hub" ctrl+a>p PATH="/opt/homebrew/bin:$PATH" taskhub --hub personal up
```

agterm can run these lines with a shorter `PATH` than your shell. The folder before `:$PATH` must be the one with `agtermctl`: `command -s agtermctl` shows it. If `command -s taskhub` shows another folder, as after a build from source, write the full path instead of `taskhub`, such as `"$HOME/.local/bin/taskhub"`.

## Daily use

1. Write what should be done in the box at the bottom of the page. The router, a Claude session under the page, chooses the project and prepares a form. Submit it to start the task.
2. The list shows the stage and the steps of each task. "Needs you" at the top counts the questions, documents to review, permissions and results that wait for you.
3. When an agent finishes, read the result and click **Done**, or write what is missing.

[docs/usage.md](docs/usage.md) describes everything: the keyboard, reviews of documents, pull requests, the GitHub inbox, autopilot, worktrees and the statistics.

```fish
taskhub status            # all hubs: running or not, and which one needs you
taskhub --hub work down   # stops the server, the agents keep running
```

## What is separate, and what is not

Separate for each hub:

- the server, agterm window, projects folder, database, page and router
- the environment of its agents, if you set `env`, for example another `GH_CONFIG_DIR`
- the GitHub account, by `github_user`, unless you name the same one twice. The hub gives its agents the token of that account as `GH_TOKEN`. It is for `gh`, and for `git` over HTTPS if `gh` is its credential helper. `git` over SSH uses your SSH keys as before
- what an agent hears from taskhub: only about tasks of its own hub

taskhub checks this:

- It does not start with a config in which two hubs share a window, a port or a part of their roots.
- A hub keeps its window and root, also after `down` and after a change of the config, until you move it or delete the window. No other hub can take them before.
- The router can read only the hub's root and the images of the hub, and cannot change files. It does not load your Claude settings, hooks and MCP servers.
- The page answers only on this Mac (`127.0.0.1`), and refuses requests from other web pages. The iPhone app of agterm reaches it through its own ssh connection.

**This is not a sandbox.** The agents run as your user, with your Claude settings:

- They can read each file that you can read, the projects and the database of the other hub included.
- They can send requests to the page of the other hub.
- All hubs use the same Claude login and other accounts, unless you separate them with `env`. An agent can still ask `gh` for the token of another account that is logged in.

If an agent must not be able to reach some data, use another macOS user or another machine.

## Change, move or delete a hub

**Title, theme, project settings, commands, `env`, `github_user`:** change them in the settings on the page, which restarts the server by itself. Or change the config, then `down` and `up`. Both restart only the server. A router, agent or second agent that runs already keeps its old command and environment, and so its old accounts; only new ones get the change. For another account:

1. Finish the open tasks, or close their sessions on the page.
2. `taskhub --hub work down`
3. In agterm, close the sessions of the router and of all agents of the hub that are left, second agents too.
4. Change the config, then `taskhub --hub work up`.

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
| "May not have been read" | Open session and look. If the text is in the conversation, or a command had its effect, click "It arrived". If it is only in the input line, it was not sent: press Return there once, look again, then click "It arrived". Otherwise delete what is left of it in the input line and click Resend. Later texts wait for your decision. "Send without it" at a later text discards the earlier one and sends what waits |
| "The agent is not listening" | Open session and write something to the agent there |
| `port … is used by …` | Stop the other program, or choose another port |
| `the hub … still uses …` | Another hub had this window or root before. Move that hub first, as the message says |
| `GitHub account … no oauth token found` | Run `gh auth login` for the account in `github_user`, or correct the name. Until then no agent starts, so that none works with another account |
| You deleted the hub's window | `down`, then `up`. The sessions are lost. Use Start again for each open task. Until `up`, another hub can take the window's name and the root |
| The Mac was restarted | `taskhub up --all`, then Start again for each task marked "Session closed" |
| Something else | Read `server.log` and `hook.log`, then `down` and `up`. Tasks and texts are in the database, and nothing is sent twice without your click |

## Development

`make build`, `make test` and `make lint`. See [CLAUDE.md](CLAUDE.md) for the parts of the code and its rules, [docs/checks.md](docs/checks.md) for what was checked with the real agterm and Claude Code, and [docs/plans](docs/plans/completed) for the design.

To release a version, push a tag such as `v0.2.0` for a commit on main. The [release workflow](.github/workflows/release.yml) tests it, publishes it at once with GoReleaser, and writes the cask to [asphodel-labs/homebrew-tap](https://github.com/asphodel-labs/homebrew-tap). It pushes there with a deploy key, whose private part is the secret `HOMEBREW_TAP_SSH_KEY` in the environment `release` of this repository.

## License

[MIT](LICENSE)
