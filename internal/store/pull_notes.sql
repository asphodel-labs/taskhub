-- Added in version 18. The notes of the user at the changes of a pull request. They go to GitHub as one review. A note that was sent or deleted
-- stays as a row, so that a page that has not seen it cannot bring it back.
CREATE TABLE pull_notes (
    id         TEXT    PRIMARY KEY,         -- made by the page, so that a note saved twice is still one
    url        TEXT    NOT NULL,            -- of the pull request, in lower case
    path       TEXT    NOT NULL,
    side       TEXT    NOT NULL CHECK (side IN ('LEFT', 'RIGHT')),
    line       INTEGER NOT NULL,            -- the last one
    start_line INTEGER NOT NULL,            -- the same for a single line
    quote      TEXT    NOT NULL,            -- these lines, to find out whether they have changed since
    text       TEXT    NOT NULL,            -- empty if the user has deleted it
    version    INTEGER NOT NULL DEFAULT 1,  -- raised by each change of the text
    attempt    TEXT    NOT NULL DEFAULT '', -- the review with which it went to GitHub, and may have arrived
    sent       INTEGER NOT NULL DEFAULT 0,  -- 1 when it is on GitHub
    page       TEXT    NOT NULL DEFAULT '', -- the page that saved it last, with the number of that change there
    number     INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
) STRICT;
