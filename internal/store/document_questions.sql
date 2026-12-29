-- Added in version 5. What the agent asks about certain lines of a document. An answer is a note with the number of the question.
CREATE TABLE document_questions (
    question_id INTEGER NOT NULL REFERENCES documents (question_id),
    number      INTEGER NOT NULL, -- from 1, in the order of the command
    line_from   INTEGER NOT NULL,
    line_to     INTEGER NOT NULL,
    text        TEXT    NOT NULL,
    options     TEXT    NOT NULL, -- JSON
    recommended INTEGER,          -- position in options
    PRIMARY KEY (question_id, number)
) STRICT;
