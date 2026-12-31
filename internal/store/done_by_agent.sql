-- Added in version 27. Whether the agent of the task marked it as done with its result, and not the user.
ALTER TABLE confirmations ADD COLUMN by_agent INTEGER NOT NULL DEFAULT 0 CHECK (by_agent IN (0, 1));
