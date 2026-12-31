-- Added in version 25. The need questions about a diff or a folder, which the user reviews in agterm.
CREATE TABLE code_reviews (
    question_id INTEGER PRIMARY KEY REFERENCES questions (id),
    review_id   TEXT    NOT NULL UNIQUE,      -- of agterm
    name        TEXT    NOT NULL,             -- what the user sees there, such as main...HEAD
    asked       TEXT    NOT NULL,             -- JSON: the questions at places in it
    notes       TEXT    NOT NULL DEFAULT '[]', -- JSON: this and the next one are what the hub read last
    replies     TEXT    NOT NULL DEFAULT '[]',
    over        INTEGER NOT NULL DEFAULT 0    -- 1 when the hub needs nothing more from agterm
) STRICT;
