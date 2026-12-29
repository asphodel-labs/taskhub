-- Added in version 15. Whether the agent talks with another agent during the whole task. peer_review is the final review.
ALTER TABLE forms ADD COLUMN peer_chat INTEGER NOT NULL DEFAULT 0 CHECK (peer_chat IN (0, 1));
