// Package demo fills a database with sample work, so that the page can be seen without agterm or Claude.
package demo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	hour = 60 // minutes
	// countdown is as long as that of the engine.
	countdown = 10 * time.Second
)

// Fill adds the sample work to a new database. dir is its folder, root the root that it is bound to. Each step
// goes through the store as in a real hub, and then the whole history moves into the past up to the next step.
func Fill(ctx context.Context, s *store.Store, dir, root string) (err error) {
	db, err := sql.Open("sqlite", filepath.Join(dir, "hub.db")) // the store cannot change times
	if err != nil {
		return fmt.Errorf("open the sample data: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	f := &filler{ctx: ctx, store: s, db: db, root: root, ago: 6 * hour}
	if f.columns, err = timeColumns(ctx, db); err != nil {
		return err
	}
	if f.router, err = f.run(0, ""); err != nil {
		return fmt.Errorf("start the router: %w", err)
	}
	for _, step := range steps {
		if err := f.passTime(step.ago); err != nil {
			return err
		}
		if err := step.do(f); err != nil {
			return fmt.Errorf("sample work %d minutes ago: %w", step.ago, err)
		}
	}
	return f.passTime(0)
}

// Autopilot counts down and answers like the engine, until the context ends. Nothing else moves in the demo.
func Autopilot(ctx context.Context, s *store.Store, report func(error)) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		page, _, err := s.Page(ctx, false)
		for _, task := range page.Tasks {
			if err == nil {
				err = s.RunAutopilot(ctx, task.ID, time.Now(), countdown)
			}
		}
		if err != nil && ctx.Err() == nil {
			report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type step struct {
	ago int // minutes
	do  func(*filler) error
}

type filler struct {
	ctx     context.Context
	store   *store.Store
	db      *sql.DB
	columns [][2]string // table and column of every time
	root    string
	ago     int // minutes from the last step to the end of the history
	router  store.Caller
	agents  map[int64]store.Caller
}

func timeColumns(ctx context.Context, db *sql.DB) (columns [][2]string, err error) {
	rows, err := db.QueryContext(ctx, `SELECT m.name, c.name FROM sqlite_master AS m, pragma_table_info(m.name) AS c
		WHERE m.type = 'table' AND c.name LIKE '%\_at' ESCAPE '\'`)
	if err != nil {
		return nil, fmt.Errorf("find the times: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var c [2]string
		if err := rows.Scan(&c[0], &c[1]); err != nil {
			return nil, fmt.Errorf("find the times: %w", err)
		}
		columns = append(columns, c)
	}
	return columns, rows.Err()
}

// passTime moves everything so far into the past, until the next step is due.
func (f *filler) passTime(ago int) error {
	by := time.Duration(f.ago-ago) * time.Minute
	f.ago = ago
	for _, c := range f.columns {
		if _, err := f.db.ExecContext(f.ctx, fmt.Sprintf("UPDATE %s SET %s = %[2]s - ?", c[0], c[1]), by.Milliseconds()); err != nil {
			return fmt.Errorf("move the history: %w", err)
		}
	}
	return nil
}

// run starts a run for a task, or for the router if taskID is 0. A task's first message is Claude's first prompt.
func (f *filler) run(taskID int64, prompt string) (c store.Caller, err error) {
	run, err := f.store.StartRun(f.ctx, taskID)
	if err != nil {
		return c, err
	}
	c = store.Caller{RunID: run.ID, PaneID: "pane-" + run.ID, ConversationID: "conversation-" + run.ID}
	if err := f.store.SetRunSession(f.ctx, run.ID, "session-"+run.ID, c.PaneID); err != nil {
		return c, err
	}
	if err := f.store.LaunchRun(f.ctx, run.ID, c.PaneID, f.root, store.Process{PID: 1}); err != nil {
		return c, err
	}
	if prompt != "" {
		if _, err := f.store.ClaimLaunch(f.ctx, run.ID); err != nil {
			return c, err
		}
	}
	if err := f.store.BindRun(f.ctx, c, filepath.Join(f.root, "no-log")); err != nil {
		return c, err
	}
	if prompt != "" {
		_, err = f.store.StartTurn(f.ctx, c, prompt, "prompt")
	}
	return c, err
}

// chat gives the router a text of the user, which do handles.
func (f *filler) chat(text string, do func(messageID int64) error) error {
	id, err := f.store.SendText(f.ctx, "", 0, text, nil)
	if err != nil {
		return err
	}
	d, err := f.store.ClaimPaste(f.ctx, f.router.RunID)
	if err != nil {
		return err
	}
	for _, phase := range []store.Phase{store.PhasePasted, store.PhaseReturnPending} {
		if err := f.store.AdvancePaste(f.ctx, d.ID, phase); err != nil {
			return err
		}
	}
	if _, err := f.store.StartTurn(f.ctx, f.router, text, "prompt"); err != nil {
		return err
	}
	if err := do(id); err != nil {
		return err
	}
	if err := f.store.Done(f.ctx, f.router, id); err != nil {
		return err
	}
	return f.store.EndTurn(f.ctx, f.router, "", 0)
}

// start makes a task from a text of the user, and its agent begins.
func start(ago int, project, title, text string) step {
	return step{ago, func(f *filler) error {
		return f.chat(text, func(id int64) error {
			r, err := f.store.StartTask(f.ctx, f.router, id, title, filepath.Join(f.root, project), nil, "")
			if err != nil {
				return err
			}
			if f.agents == nil {
				f.agents = map[int64]store.Caller{}
			}
			f.agents[r.Task], err = f.run(r.Task, text)
			return err
		})
	}}
}

func ask(ago int, question, answer string) step {
	return step{ago, func(f *filler) error {
		return f.chat(question, func(id int64) error {
			_, err := f.store.AnswerInChat(f.ctx, f.router, id, answer)
			return err
		})
	}}
}

func offer(ago int, task int64, text string) step {
	return step{ago, func(f *filler) error {
		return f.chat(text, func(id int64) error {
			_, err := f.store.Offer(f.ctx, f.router, id, task, nil)
			return err
		})
	}}
}

func stage(ago int, task int64, stage, phrase string, left int64) step {
	return step{ago, func(f *filler) error { return f.store.SetStage(f.ctx, f.agents[task], stage, phrase, &left) }}
}

func plan(ago int, task int64, done int, steps ...string) step {
	return step{ago, func(f *filler) error { return f.store.SetPlan(f.ctx, f.agents[task], steps, done) }}
}

func need(ago int, task int64, source store.Source, text string, recommended *int, options ...string) step {
	return step{ago, func(f *filler) error {
		if _, err := f.store.OpenQuestion(f.ctx, f.agents[task], store.Question{Source: source, Text: text, Options: options, Recommended: recommended}); err != nil {
			return err
		}
		if source == store.SourcePermission { // it belongs to a turn that goes on
			return nil
		}
		return f.store.EndTurn(f.ctx, f.agents[task], text, 0)
	}}
}

// finish ends a task as the hub does: its session closes.
func finish(ago int, task int64, kind store.ResultKind, result string) step {
	return step{ago, func(f *filler) error {
		c := f.agents[task]
		if err := f.store.Finish(f.ctx, c, result, kind); err != nil {
			return err
		}
		if err := f.end(c); err != nil {
			return err
		}
		return f.store.ForgetSession(f.ctx, task, "session-"+c.RunID)
	}}
}

func lose(ago int, task int64) step {
	return step{ago, func(f *filler) error { return f.end(f.agents[task]) }}
}

func (f *filler) end(c store.Caller) error {
	run, err := f.store.Run(f.ctx, c.RunID)
	if err != nil {
		return err
	}
	return f.store.EndRun(f.ctx, c.RunID, "", store.LogRead{Path: run.LogPath, From: run.LogOffset, Offset: run.LogOffset})
}
