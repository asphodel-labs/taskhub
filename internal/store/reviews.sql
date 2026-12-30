-- Added in version 19. Whether a task was started with "Start review" in the inbox. An item leaves the inbox with its task_id, so the task
-- keeps this itself. The name is not "review", because queries of pull requests read that column of theirs together with
-- tasks. Tasks from before are found by their first text, which the hub wrote.
ALTER TABLE tasks ADD COLUMN is_review INTEGER NOT NULL DEFAULT 0 CHECK (is_review IN (0, 1));
UPDATE tasks SET is_review = 1 WHERE id IN (
    SELECT task_id FROM messages WHERE id IN (SELECT min(id) FROM messages WHERE task_id IS NOT NULL GROUP BY task_id)
        AND author = 'user' AND recipient = 'task' AND source_id IS NULL AND ( -- the text of a form or of the router has a source
            body GLOB 'Review the pull request https://github.com/*/pull/*. Tell me what you found, with the places in the code. *Ask me before you push, merge, or write anything on GitHub.*'
            OR body GLOB '/* https://github.com/*/pull/*' || char(10, 10) || 'Ask me before you push, merge, or write anything on GitHub.*'));
-- A trigger, so that a server from before the upgrade marks its tasks too: a hook can upgrade the database while it runs.
CREATE TRIGGER mark_review AFTER UPDATE OF task_id ON inbox
    WHEN OLD.task_id IS NULL AND NEW.task_id IS NOT NULL AND NEW.reason IN ('review', 'open')
    BEGIN UPDATE tasks SET is_review = 1 WHERE id = NEW.task_id; END;
