-- Added in version 10. The color of each label on GitHub that the inbox has shown. A label keeps it for good.
CREATE TABLE label_colors (
    name  TEXT    PRIMARY KEY,                           -- in lower case
    color INTEGER NOT NULL                               -- .l0, .l1 and so on in style.css
) STRICT;
ALTER TABLE inbox ADD COLUMN labels TEXT NOT NULL DEFAULT '[]';                      -- JSON list of names
ALTER TABLE inbox ADD COLUMN bot INTEGER NOT NULL DEFAULT 0 CHECK (bot IN (0, 1));  -- the author is a bot
