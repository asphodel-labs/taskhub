-- Added in version 25. The reviews of agterm at the changes of a pull request. One that is over keeps its row until
-- the next review of the pull request.
CREATE TABLE pull_reviews (
    id        TEXT    PRIMARY KEY,        -- of agterm
    url       TEXT    NOT NULL,           -- of the pull request, in lower case
    project   TEXT    NOT NULL,           -- the folder of the clone
    base      TEXT    NOT NULL,           -- this and the next one are the commits that it compares
    head      TEXT    NOT NULL,
    notes     TEXT    NOT NULL,           -- JSON: what the hub read last, with the rows of pull_notes that have it
    submitted INTEGER NOT NULL DEFAULT 0  -- 0 while it may be open, 1 when the user has submitted it, 2 when it is over without that
) STRICT;
