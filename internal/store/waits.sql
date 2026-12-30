-- Added in version 20. Until when the agent of a task waits, if it gave a time with its stage "waiting".
ALTER TABLE tasks ADD COLUMN wait_until INTEGER;
-- the turn_no in which the agent reported that it waits, or a later turn that only read a note of the hub; 0 for none
ALTER TABLE runs ADD COLUMN wait_turn INTEGER NOT NULL DEFAULT 0;
