# Open all sessions of a hub in one agterm workspace

## Result for you

- The hub opens every new task session in one workspace of its window, called `projects`. It creates the workspace if it is missing.
- Your own sessions in other workspaces no longer collect tasks, also if they are in the same folder.
- `workspace = "..."` in the config of a hub sets another name. You can also set it in the settings on the page.

## Why it happens today

The hub already creates a missing project session in the workspace `projects`. But before that, it takes the first top-level session in the whole window that is in the folder of the project (`projectSession` in `internal/engine/open.go`). If that is a terminal of yours in another workspace, all tasks of the project go under it.

## Decisions

### 1. Where a new task session goes

1. The hub looks only in the workspace of the project, for the first top-level session in the project's folder.
2. If there is one, the task goes under it, as today.
3. If there is none, the hub opens a session for the project there, with the project's name, and puts the task under it.

Step 3 also stays as it is today. The other reading of your text is that the first task itself becomes the top-level session, and later tasks go under it. I advise against that: agterm closes the sessions below a session together with it, so closing the first task would end the others. The hub also never closes a session that has others below it, so the first task would stay open.

### 2. Sessions that are already open

They stay where they are. Only new sessions follow the new rule. A task that you write to again keeps its session if that is still open; otherwise it gets a new one in the workspace.

Moving them is possible with `agtermctl session move`, but the hub cannot tell whether you put a session somewhere yourself.

### 3. The router

It stays in its own workspace `taskhub`, with the page of the hub. It belongs to no project.

### 4. The name in the config

- New key `workspace` of a hub, default `projects`. It is also in the settings on the page, under **General**.
- The key `workspace` of a single project exists already and stays. It wins over the one of the hub. Without it, all projects are in one workspace.
- After a change of the name, new sessions go into the new workspace. The old one stays with its sessions.

### 5. A project that is no longer in the hub

The hub now needs the project's settings before it looks for a session. So a new task of a project that you have excluded in the meantime fails with "is no longer a project of this hub", also if a session of the project is still open. Today it fails only without such a session.

## Implementation

Tests come with the code of each task, and `make test` and `make lint` must pass before the next one.

### Task 1: The key `workspace` of a hub

**Files:**
- Modify: `internal/config/config.go`, `internal/config/projects.go`, `internal/config/edit.go`
- Modify: `web/settings.js`
- Modify: `internal/config/config_test.go`, `internal/config/projects_test.go`, `internal/config/edit_test.go`

- [x] read `workspace` of a hub, with `projects` as the default, and give it to each project without its own
- [x] add it to `Settings`, `Defaults`, `settingsOf`, `setTo` and `edit`, and to **General** in `web/settings.js`
- [x] tests: default, name of the hub, a project's own name wins, and an edit from the page writes and removes the key

### Task 2: Look for the project session only in its workspace

**Files:**
- Modify: `internal/engine/open.go`, `internal/agterm/tree.go`
- Modify: `internal/engine/engine_test.go`, `internal/engine/open_test.go`, `internal/e2e/fakes_test.go`

- [x] check with the real agterm, in a temporary window, how it compares workspace names (upper and lower case, spaces), and compare in the same way: otherwise each task would open one more project session. Record the result in `docs/checks.md`
- [x] keep the name of the workspace with each session, and find the project before the search for its session
- [x] let both fake agterms keep the workspace of each session
- [x] tests: a session in the same folder but another workspace is ignored; one in the right workspace is used; a missing one is opened there once for two tasks; a task with an open session elsewhere keeps it

### Task 3: Documents and final checks

**Files:**
- Modify: `README.md`, `config.example.toml`, `docs/usage.md`

- [x] describe the key, and where sessions open
- [x] run `make test`, `make lint` and `go test -race ./...`
- [ ] review with `revmux`, fix the real problems, repeat until none is left
- [ ] move this plan to `docs/plans/completed/`

## Not part of this

- Moving or regrouping open sessions.
- Removing workspaces that have become empty.
