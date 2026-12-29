-- Added in version 4. The last list of notes that each page has saved for a document, see NotesSave.
CREATE TABLE note_saves (
    question_id INTEGER NOT NULL REFERENCES documents (question_id),
    page        TEXT    NOT NULL,
    number      INTEGER NOT NULL,
    notes       TEXT    NOT NULL, -- JSON, as in documents
    PRIMARY KEY (question_id, page)
) STRICT;
