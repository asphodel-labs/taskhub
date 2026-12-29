-- Schema of a hub's database, version 1. store.go runs it once, when it creates the file, then the
-- files of the later versions, such as pulls.sql, and then adds the revision triggers to every table.
--
-- Times are Unix milliseconds. A number that is not set is NULL, a text that is not set is ''.

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

INSERT INTO meta (key, value) VALUES ('autopilot', '0'), ('chat_read', '0'), ('revision', '1');

CREATE TABLE tasks (
    id           INTEGER PRIMARY KEY,
    title        TEXT    NOT NULL,
    project_path TEXT    NOT NULL,
    state        TEXT    NOT NULL DEFAULT 'new'
        CHECK (state IN ('new', 'opening', 'running', 'done', 'lost', 'moved')),
    stage        TEXT    NOT NULL DEFAULT ''
        CHECK (stage IN ('', 'analyzing', 'planning', 'implementing', 'reviewing', 'finalizing', 'waiting')),
    phrase       TEXT    NOT NULL DEFAULT '',
    steps        TEXT    NOT NULL DEFAULT '[]', -- JSON
    steps_done   INTEGER NOT NULL DEFAULT 0,
    left_min     INTEGER,
    left_at      INTEGER,
    autopilot    INTEGER NOT NULL DEFAULT 0 CHECK (autopilot IN (0, 1)),
    result       TEXT    NOT NULL DEFAULT '',
    result_kind  TEXT    NOT NULL DEFAULT '' CHECK (result_kind IN ('', 'good', 'bad', 'answer')),
    reported     INTEGER NOT NULL DEFAULT 0 CHECK (reported IN (0, 1)), -- the agent gave the result with "finish"
    unread       INTEGER NOT NULL DEFAULT 0 CHECK (unread IN (0, 1)), -- the user has not confirmed the result yet
    draft        TEXT    NOT NULL DEFAULT '',
    draft_question INTEGER NOT NULL DEFAULT 0,          -- the question that was open when the user began the draft, 0 for none
    created_at   INTEGER NOT NULL,
    finished_at  INTEGER
) STRICT;

CREATE TABLE runs (
    id              TEXT    PRIMARY KEY,                -- random, passed as TASKHUB_RUN, new for each restart of its pane
    task_id         INTEGER REFERENCES tasks (id),      -- NULL for the router
    state           TEXT    NOT NULL DEFAULT 'starting' CHECK (state IN ('starting', 'active', 'ended')),
    session_id      TEXT    NOT NULL DEFAULT '',
    pane_id         TEXT    NOT NULL DEFAULT '',
    pid             INTEGER,
    pid_started     INTEGER,                            -- microseconds, tells Claude from a later process with its pid
    conversation_id TEXT    NOT NULL DEFAULT '',
    turn            TEXT    NOT NULL DEFAULT 'idle' CHECK (turn IN ('busy', 'idle')),
    turn_no         INTEGER NOT NULL DEFAULT 0,
    turn_ended_at   INTEGER,
    last_words      TEXT    NOT NULL DEFAULT '',
    background      INTEGER NOT NULL DEFAULT 0,         -- background tasks still running when the turn ended, -1 if not known
    settled_turn    INTEGER NOT NULL DEFAULT 0,         -- the turn_no whose silent end the router has judged
    asked_turn      INTEGER NOT NULL DEFAULT 0,         -- the turn_no whose silent end the router was asked about
    notice_id       INTEGER REFERENCES messages (id),   -- the message that asked
    waiter_pid      INTEGER,
    waiter_started  INTEGER,                            -- as pid_started
    log_path        TEXT    NOT NULL DEFAULT '',
    log_offset      INTEGER NOT NULL DEFAULT 0,
    started_at      INTEGER NOT NULL,
    closing         INTEGER NOT NULL DEFAULT 0 CHECK (closing IN (0, 1)) -- ended to close its session, which no other run uses
) STRICT;

CREATE TABLE messages (
    id          INTEGER PRIMARY KEY,
    task_id     INTEGER REFERENCES tasks (id),
    recipient   TEXT    NOT NULL CHECK (recipient IN ('task', 'router', 'user')),
    author      TEXT    NOT NULL CHECK (author IN ('user', 'agent', 'router', 'autopilot', 'system')),
    kind        TEXT    NOT NULL
        CHECK (kind IN ('text', 'stage', 'step', 'question', 'answer', 'result', 'note')),
    body        TEXT    NOT NULL,
    source_id   INTEGER REFERENCES messages (id),       -- the user's original message
    question_id INTEGER REFERENCES questions (id),
    offer_id    INTEGER REFERENCES offers (id),
    idle_only   INTEGER NOT NULL DEFAULT 0 CHECK (idle_only IN (0, 1)),
    run_id      TEXT    REFERENCES runs (id),           -- set when the message is sent
    prompt_id   TEXT    NOT NULL DEFAULT '',
    state       TEXT    NOT NULL
        CHECK (state IN ('shown', 'queued', 'sending', 'delivered', 'uncertain', 'unsent', 'checking')),
    resend      INTEGER NOT NULL DEFAULT 0 CHECK (resend IN (0, 1)),
    reopened    INTEGER NOT NULL DEFAULT 0 CHECK (reopened IN (0, 1)), -- resend has reopened the task
    expired     INTEGER NOT NULL DEFAULT 0 CHECK (expired IN (0, 1)), -- idle_only, and what it was meant for is over
    handled     TEXT    NOT NULL DEFAULT '' CHECK (handled IN ('', 'yes', 'no', 'dismissed')),
    reason      TEXT    NOT NULL DEFAULT '',
    send_key    TEXT UNIQUE,                            -- chosen by the page, so that a repeated request sends nothing
    created_at  INTEGER NOT NULL
) STRICT;

-- not counting one of autopilot that was withdrawn, see takeOver
CREATE UNIQUE INDEX one_answer_per_question ON messages (question_id) WHERE kind = 'answer' AND state <> 'unsent';
CREATE UNIQUE INDEX one_message_per_offer ON messages (offer_id);

CREATE TABLE deliveries (
    id         INTEGER PRIMARY KEY,
    message_id INTEGER NOT NULL REFERENCES messages (id),
    run_id     TEXT    NOT NULL REFERENCES runs (id),
    way        TEXT    NOT NULL CHECK (way IN ('launch', 'paste', 'wake', 'tool')),
    phase      TEXT    NOT NULL DEFAULT ''              -- only for paste
        CHECK (phase IN ('', 'paste pending', 'pasted', 'return pending')),
    text       TEXT    NOT NULL,                        -- what Claude must report
    receipt    TEXT    NOT NULL DEFAULT '',             -- only for wake and tool
    prompt_id  TEXT    NOT NULL DEFAULT '',             -- only for launch and paste, set by the prompt that proves it
    state      TEXT    NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'delivered', 'uncertain', 'closed')),
    started_at INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX one_unresolved_delivery_per_run ON deliveries (run_id) WHERE state IN ('open', 'uncertain');
CREATE UNIQUE INDEX one_unresolved_delivery_per_message ON deliveries (message_id) WHERE state IN ('open', 'uncertain');

CREATE TABLE questions (
    id          INTEGER PRIMARY KEY,
    task_id     INTEGER NOT NULL REFERENCES tasks (id),
    run_id      TEXT    NOT NULL REFERENCES runs (id) ON UPDATE CASCADE, -- the router can ask before the launch, see RenewRun
    turn_no     INTEGER NOT NULL DEFAULT 0,             -- of the run, when it was asked
    source      TEXT    NOT NULL CHECK (source IN ('need', 'permission', 'silence', 'router')),
    text        TEXT    NOT NULL,
    options     TEXT    NOT NULL DEFAULT '[]',          -- JSON
    recommended INTEGER,                                -- position in options, from 0
    state       TEXT    NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'answered', 'closed')),
    answer      TEXT    NOT NULL DEFAULT '',
    answered_by TEXT    NOT NULL DEFAULT '',
    auto_at     INTEGER,                                -- when autopilot answers, NULL while it does not count down
    held        INTEGER NOT NULL DEFAULT 0 CHECK (held IN (0, 1)),
    opened_at   INTEGER NOT NULL,
    resolved_at INTEGER,                                -- when it was answered or closed
    -- the rest is only for a permission request
    hook_pid    INTEGER,
    hook_started INTEGER,                               -- as pid_started
    agent_id    TEXT    NOT NULL DEFAULT '',            -- empty for the main agent
    prompt_id   TEXT    NOT NULL DEFAULT '',
    tool        TEXT    NOT NULL DEFAULT '',
    input       TEXT    NOT NULL DEFAULT '',            -- JSON with sorted keys
    ran         INTEGER NOT NULL DEFAULT 0 CHECK (ran IN (0, 1)), -- allowed in the hub, and the end of its tool call was seen
    CHECK ((state = 'open') = (resolved_at IS NULL))
) STRICT;

CREATE TABLE offers (
    id          INTEGER PRIMARY KEY,
    task_id     INTEGER NOT NULL REFERENCES tasks (id),
    run_id      TEXT    NOT NULL REFERENCES runs (id),
    question_id INTEGER REFERENCES questions (id),      -- the task's newest need or silence at that time; if it is still open, the offer answers it
    message_id  INTEGER NOT NULL REFERENCES messages (id),
    text        TEXT    NOT NULL,
    state       TEXT    NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'sent', 'dismissed', 'expired'))
) STRICT;

CREATE TABLE actions (
    id         INTEGER PRIMARY KEY,
    message_id INTEGER REFERENCES messages (id),
    action     TEXT    NOT NULL CHECK (action IN ('start', 'forward', 'offer', 'answer', 'say', 'ask')),
    target     TEXT    NOT NULL DEFAULT '',
    text       TEXT    NOT NULL DEFAULT '',
    result     TEXT    NOT NULL,                        -- JSON
    created_at INTEGER NOT NULL,
    CHECK (message_id IS NOT NULL OR action = 'say')
) STRICT;

CREATE UNIQUE INDEX one_action_per_message ON actions (message_id, action, target, text);

CREATE TABLE attachments (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,       -- unsent uploads are deleted; their ids must not come back
    message_id INTEGER REFERENCES messages (id),        -- NULL until the text is sent
    position   INTEGER NOT NULL DEFAULT 0,
    name       TEXT    NOT NULL,
    mime       TEXT    NOT NULL,
    path       TEXT    NOT NULL,                        -- inside the hub's data folder
    created_at INTEGER NOT NULL
) STRICT;

-- The times in which a task was closed. ended_at is NULL until it is reopened.
CREATE TABLE pauses (
    task_id    INTEGER NOT NULL REFERENCES tasks (id),
    started_at INTEGER NOT NULL,
    ended_at   INTEGER
) STRICT;

CREATE TABLE estimates (
    task_id   INTEGER NOT NULL REFERENCES tasks (id),
    given_min INTEGER NOT NULL,
    given_at  INTEGER NOT NULL
) STRICT;
