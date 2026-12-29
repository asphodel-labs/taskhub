# Dialogs of the second agent in the hub

## Overview

The agent from `agent.second` does not report, so the hub did not show that it waits for an answer. Now the hub reads its dialog from the screen of the right pane, shows it as a question of the task, and presses the digit of the user's answer.

- **Source:** backlog item `docs/backlog/dialogs-of-the-second-agent.md`. The article says that its hub reads the dialog of the second agent from the screen, and that the user can answer it from there.
- **Observed screens:** "Dialogs of a second agent" in `docs/checks.md`.

**Not in this plan**
- Answers without a digit, several answers, and answers in the user's own words: the hub shows the question, and the user opens the session.
- Reports, results or messages of the second agent.

## Design

- **Read:** `agterm.ReadDialog` accepts only a known form. Options are offered only if the whole dialog is on the screen, the numbers run from 1 without a gap, and exactly one option is chosen.
- **Look:** `engine.second` looks every 3 s, only if the hub has `agent.second` and a program runs in the right pane. A change counts after two equal looks, because a screen can be read while it is drawn.
- **Save:** a question with the source `permission` and a row in the new table `dialogs` (version 5). So it has only its options, and autopilot does not answer it. The end of a turn of the main agent does not close it, and texts for the main agent do not wait for it.
- **Answer:** the server reads the screen again and compares it with the question. If it differs, nothing is pressed. Otherwise it saves the answer first and then presses the digit, so two clicks press one key. If the dialog is still there after 5 s, the hub asks again.

A key can still reach another dialog if the screen changes between the last look and the key.

## Tasks

- [x] look at real dialogs of Codex and Claude Code
- [x] read a dialog: `internal/agterm/dialog.go`
- [x] save it as a question: `internal/store/dialogs.go`, `dialogs.sql`
- [x] look at the screen: `internal/engine/second.go`
- [x] answer with a key: `answerDialog` in `internal/server/actions.go`
- [x] show it on the page and in `make demo`
- [x] check it with the real Codex, update README and `docs/checks.md`
