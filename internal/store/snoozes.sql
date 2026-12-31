-- Added in version 24. Until when the user does not want to see a task, 0 or a past time if it is not snoozed.
ALTER TABLE tasks ADD COLUMN snoozed_until INTEGER NOT NULL DEFAULT 0;
