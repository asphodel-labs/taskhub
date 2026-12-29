-- Added in version 5. The questions that the hub has read from the screen of a second agent. They are permission
-- requests without a hook.
CREATE TABLE dialogs (
    question_id INTEGER PRIMARY KEY REFERENCES questions (id),
    pane_id     TEXT NOT NULL
) STRICT;
