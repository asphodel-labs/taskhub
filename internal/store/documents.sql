-- Added in version 3. The document of a need that asks the user to review it.
CREATE TABLE documents (
    question_id INTEGER PRIMARY KEY REFERENCES questions (id),
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('markdown', 'diff', 'text')),
    body        TEXT NOT NULL,
    notes       TEXT NOT NULL DEFAULT '[]' -- JSON: [{"from":12,"to":15,"text":"..."}], from 0 is a note on the whole file
) STRICT;
