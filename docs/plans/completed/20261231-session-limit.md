# Limit the open sessions, and queue the tasks above the limit

## Result for you

- A hub has at most 25 task sessions open. `max_sessions` in the config changes that for each hub.
- Above the limit, a task shows **Queued** and starts by itself as soon as a session is free.
- While a task is queued, the hub closes the done session that you used longest ago, and starts the next task.

You chose: a limit for each hub, a second agent does not count extra, 25 instead of 50, and unmerged work closes last.

## Decisions

### 1. The limit is for each hub

Measured on this Mac on 31 December: macOS allows 511 terminals (`kern.tty.ptmx_max`). The two hub windows have 33 panes, and 66 terminals are in use, so a pane takes 2. A task with a second agent has 2 panes, so it takes 4.

- 25 sessions with a second agent are 50 panes, so up to 100 terminals in one hub and 200 in both. That leaves about 310 for the router, the project sessions, your own terminals and the commands of agents.
- One limit for all hubs would need state that the hubs share. Today each server knows only its own database and window.

### 2. What counts

- Every task session that is still open in agterm counts as one, also that of a lost task, and one that the hub could not close. A task that is just starting counts too.
- A second agent does not count extra: it is a pane of the same session.
- The router, the project sessions and sessions that you opened yourself do not count. The hub does not close them.

### 3. The queue

- The tasks start by number, the lowest first. A done task that you write to again keeps its number, so it comes before newer tasks. Codex would order by waiting time instead.
- A task whose own session is still open needs no new one, so it never waits.
- The queue is in the database already (tasks in the state `new`), so it survives a restart of the hub.
- If you set a lower limit, no running task is stopped. New ones wait until enough sessions have closed.

### 4. Which sessions close early

Only when a task is queued and no session is free. The hub closes one per pass (1.5 s), and the one used longest ago goes first. "Used" is the last time that you had it open or its agent ended a turn.

These never close early:

- the task is not done, or you have not clicked **Done** yet
- an agent reports work, or something runs or may run in the background
- a question or a text of the task is open
- you have the session open, also on a phone, or it has a terminal that the hub did not open
- it has a second agent, and was used less than an hour ago: the hub cannot tell for sure that a second agent is idle. The same hour applies today after the merge of a review

`close_after_hours` does not matter here, also if it is `0`. The README says so then.

If a session could not be closed and is still open, it counts, also after the task got a new session. Until it is gone, the hub closes no other session early, also after a restart: otherwise a failure of agterm could end one done task after the other. The hub does not try again, because you may be using it. You close it with **Close session** or in agterm.

### 5. Done tasks with unmerged work or an open pull request

They close early too, but only when no other done session can. The branch, the pull request and the conversation stay, and so does a worktree with work that is not merged or not committed. A worktree without any work of its own goes, as after every closed session. If you write to the task again, a new agent starts and can read the conversation. Only what the old agent had in its context is lost.

### 6. If nothing can close

The tasks stay queued, and the page says that they wait for a free session. The hub never closes a session with open work.

### 7. Waiting in the queue is not work

Otherwise hours in the queue would count as work in Stats and in the time estimates. So the time in the queue is a pause, as after a finished task.

## Not in this change

- A button to cancel a queued task.
- One limit for all hubs together.

## Steps

1. Config: `max_sessions`, default 25, at least 1. Also in `config.example.toml` and `README.md`.
2. Store: the sessions of all tasks, the check for an early close with and without unmerged work, and the pause for the time in the queue. No new version of the database.
3. Engine: count the sessions, start only as many tasks as fit, close one done session if a task is still queued.
4. Page: **Queued**, with "Waits for a free session", for a task without a session.
5. `docs/usage.md`: the limit, the queue and what closes early.

Tests: limit reached and not reached, order of the queue, a reopened task with and without its session, each reason that keeps a session open, unmerged work last, a recent second agent, a close that fails, also with a restart and a new session of the same task, a restart of the server, a lower limit, and the time in the queue.
