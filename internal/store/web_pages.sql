-- Added in version 7. The need questions that the hub opened for a webrev page in an agent's session.
CREATE TABLE web_pages (
    question_id INTEGER PRIMARY KEY REFERENCES documents (question_id),
    page_id     TEXT NOT NULL UNIQUE, -- of agterm: each page is shown once
    pane        TEXT NOT NULL,        -- that the page covers, empty for the whole session
    path        TEXT NOT NULL         -- of the file, as webrev names it in its notes
) STRICT;
