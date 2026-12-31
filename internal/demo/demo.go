// Package demo fills a database with sample work, so that the page can be seen without agterm or Claude.
package demo

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"path/filepath"
	"time"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/images"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	hour = 60 // minutes
	// countdown is as long as that of the engine.
	countdown = 10 * time.Second
)

// Fill adds the sample work to a new database. dir is its folder, root the root that it is bound to. Each step
// goes through the store as in a real hub, but no file outside dir belongs to it, and then the whole history moves into the past up to the next step.
func Fill(ctx context.Context, s *store.Store, dir, root string) error {
	f, err := fill(ctx, s, dir, root, steps)
	if err != nil {
		return err
	}
	return f.inbox()
}

// fill does steps, and returns what can do more of them at the present time.
func fill(ctx context.Context, s *store.Store, dir, root string, steps []step) (_ *filler, err error) {
	db, err := sql.Open("sqlite", filepath.Join(dir, "hub.db")) // the store cannot change times
	if err != nil {
		return nil, fmt.Errorf("open the sample data: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	f := &filler{ctx: ctx, store: s, db: db, dir: dir, root: root, ago: 6 * hour,
		agents: map[int64]store.Caller{}, asked: map[int64]int64{}}
	if f.columns, err = timeColumns(ctx, db); err != nil {
		return nil, err
	}
	if f.router, _, err = f.run(0); err != nil {
		return nil, fmt.Errorf("start the router: %w", err)
	}
	for _, step := range steps {
		if err := f.passTime(step.ago); err != nil {
			return nil, err
		}
		if err := step.do(f); err != nil {
			return nil, fmt.Errorf("sample work %d minutes ago: %w", step.ago, err)
		}
	}
	return f, f.passTime(0)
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
	dir     string      // of the database
	root    string
	ago     int // minutes from the last step to the end of the history
	router  store.Caller
	agents  map[int64]store.Caller
	asked   map[int64]int64 // the last question of each task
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

// run starts a run for a task, or for the router if taskID is 0. A task's first message is Claude's first prompt, which
// run returns.
func (f *filler) run(taskID int64) (c store.Caller, prompt string, err error) {
	run, err := f.store.StartRun(f.ctx, taskID)
	if err != nil {
		return c, "", err
	}
	c = store.Caller{RunID: run.ID, PaneID: "pane-" + run.ID, ConversationID: "conversation-" + run.ID}
	if err := f.store.SetRunSession(f.ctx, run.ID, "session-"+run.ID, c.PaneID); err != nil {
		return c, "", err
	}
	if err := f.store.LaunchRun(f.ctx, run.ID, c.PaneID, f.root, store.Process{PID: 1}); err != nil {
		return c, "", err
	}
	if taskID != 0 {
		d, err := f.store.ClaimLaunch(f.ctx, run.ID)
		if err != nil {
			return c, "", err
		}
		prompt = d.Text
	}
	if err := f.store.BindRun(f.ctx, c, filepath.Join(f.dir, "no-log")); err != nil {
		return c, "", err
	}
	if taskID != 0 {
		_, err = f.store.StartTurn(f.ctx, c, prompt, "prompt")
	}
	return c, prompt, err
}

// chat gives the router a text of the user, which do handles, and the router finishes it.
func (f *filler) chat(text string, do func(messageID int64) error) error {
	return f.route(text, nil, func(id int64) error { return errors.Join(do(id), f.store.Done(f.ctx, f.router, id)) })
}

// route gives the router a text of the user with images, which do handles.
func (f *filler) route(text string, images []int64, do func(messageID int64) error) error {
	id, err := f.store.SendText(f.ctx, "", 0, text, images)
	if err != nil {
		return err
	}
	if _, err := f.paste(f.router); err != nil {
		return err
	}
	if _, err := f.store.StartTurn(f.ctx, f.router, text, "prompt"); err != nil {
		return err
	}
	if err := do(id); err != nil {
		return err
	}
	return f.store.EndTurn(f.ctx, f.router, "", 0)
}

// paste gives the next text of the user to an idle agent, up to Return.
func (f *filler) paste(c store.Caller) (store.Delivery, error) {
	d, err := f.store.ClaimPaste(f.ctx, c.RunID)
	if err != nil {
		return d, err
	}
	for _, phase := range []store.Phase{store.PhasePasted, store.PhaseReturnPending} {
		if err := f.store.AdvancePaste(f.ctx, d.ID, phase); err != nil {
			return d, err
		}
	}
	return d, nil
}

// create makes a form from a message of the user, which the user submits, and the agent begins.
func (f *filler) create(messageID int64, project, title, text string, part *string, detail string) error {
	path := filepath.Join(f.root, project)
	r, err := f.store.AddForm(f.ctx, f.router, messageID, title, path, part, detail)
	if err != nil {
		return err
	}
	if detail != "" {
		text += "\n\n" + detail
	}
	in := store.FormInput{ProjectPath: path, Title: title, Description: text}
	task, err := f.store.SubmitForm(f.ctx, r.Form, in, prompts.NewTask(in, config.Hub{}))
	if err != nil {
		return err
	}
	f.agents[task], _, err = f.run(task)
	return err
}

// form lets the router prepare a new task, which waits for the user.
func form(ago int, project, title, text, detail string) step {
	return step{ago, func(f *filler) error {
		return f.chat(text, func(id int64) error {
			_, err := f.store.AddForm(f.ctx, f.router, id, title, filepath.Join(f.root, project), nil, detail)
			return err
		})
	}}
}

// propose lets the agent of a task propose a new one, which waits for the user.
func propose(ago int, task int64, project, title, description string) step {
	return step{ago, func(f *filler) error {
		_, err := f.store.Propose(f.ctx, f.agents[task], project, filepath.Join(f.root, project), title, description)
		return err
	}}
}

// picture saves an image with a page before and after a change, and returns it.
func (f *filler) picture(name string) (store.Attachment, error) {
	var b bytes.Buffer
	if err := png.Encode(&b, beforeAndAfter()); err != nil {
		return store.Attachment{}, fmt.Errorf("draw %s: %w", name, err)
	}
	return images.Save(f.dir, name, b.Bytes())
}

// beforeAndAfter draws two small pages: a dark one with a bright box, and one where the box is dark too.
func beforeAndAfter() image.Image {
	const width, height = 560, 300
	page, bright, dim, line := color.RGBA{34, 36, 42, 255}, color.RGBA{246, 246, 240, 255}, color.RGBA{52, 56, 66, 255}, color.RGBA{128, 134, 148, 255}
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	fill := func(x, y, w, h int, c color.Color) {
		draw.Draw(picture, image.Rect(x, y, x+w, y+h), image.NewUniform(c), image.Point{}, draw.Src)
	}
	fill(0, 0, width, height, line)
	for i, box := range []color.Color{bright, dim} {
		left := 10 + i*275
		fill(left, 10, 265, height-20, page)
		fill(left+20, 32, 120, 10, line)
		fill(left+20, 54, 215, 5, line)
		fill(left+20, 68, 180, 5, line)
		fill(left+20, 92, 225, 110, box)
		for n, w := range []int{90, 150, 120, 60} {
			fill(left+34, 108+n*22, w, 6, line)
		}
		fill(left+20, 222, 205, 5, line)
		fill(left+20, 236, 140, 5, line)
	}
	return picture
}

// start makes a task from a text of the user, and its agent begins.
func start(ago int, project, title, text string) step {
	return step{ago, func(f *filler) error {
		err := f.chat(text, func(id int64) error { return f.create(id, project, title, text, nil, "") })
		return errors.Join(err, f.readNotes())
	}}
}

// readNotes lets each agent that works read what the hub tells it about a new task: a real one gets that after its
// next tool call.
func (f *filler) readNotes() error {
	for task, c := range f.agents {
		d, err := f.store.ClaimTool(f.ctx, c, plainText)
		if errors.Is(err, store.ErrTurn) || errors.Is(err, store.ErrRunNotActive) || errors.Is(err, store.ErrNoMessage) {
			continue
		}
		if err == nil {
			err = f.arrives(task, d.Text)
		}
		if err != nil {
			return fmt.Errorf("task %d reads its note: %w", task, err)
		}
	}
	return nil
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
		return f.need(task, store.Question{Source: source, Text: text, Options: options, Recommended: recommended})
	}}
}

func (f *filler) need(task int64, q store.Question) (err error) {
	if f.asked[task], err = f.store.OpenQuestion(f.ctx, f.agents[task], q); err != nil || q.Source == store.SourcePermission {
		return err // a permission request belongs to a turn that goes on
	}
	return f.store.EndTurn(f.ctx, f.agents[task], q.Text, 0)
}

// second shows a question of the second agent.
func second(ago int, task int64, text string, options ...string) step {
	return step{ago, func(f *filler) error {
		return f.store.SetDialog(f.ctx, f.agents[task].RunID, &store.Question{Text: store.SecondAsks + text, Options: options, Pane: "right"}, time.Now())
	}}
}

// review asks the user to read a document.
func review(ago int, task int64, d store.Document, text string, options ...string) step {
	return step{ago, func(f *filler) error {
		return f.need(task, store.Question{Source: store.SourceNeed, Text: text, Options: options, Document: &d})
	}}
}

// needWithPicture is need with a recommended first answer and an image.
func needWithPicture(ago int, task int64, text string, options ...string) step {
	return step{ago, func(f *filler) error {
		picture, err := f.picture("before-and-after.png")
		if err != nil {
			return err
		}
		return f.need(task, store.Question{Source: store.SourceNeed, Text: text, Options: options, Recommended: &first, Images: []store.Attachment{picture}})
	}}
}

// reply answers the last question of a task, and the agent goes on.
func reply(ago int, task int64, text string) step {
	return step{ago, func(f *filler) error {
		if err := f.store.Answer(f.ctx, f.asked[task], store.AuthorUser, text); err != nil {
			return err
		}
		d, err := f.paste(f.agents[task])
		if err != nil {
			return err
		}
		_, err = f.store.StartTurn(f.ctx, f.agents[task], d.Text, "prompt")
		return err
	}}
}

// tell adds something that the agent says while it works.
func tell(ago int, task int64, text string) step {
	return step{ago, func(f *filler) error {
		_, err := f.store.AddMessage(f.ctx, store.Message{TaskID: task, Recipient: store.ToUser, Author: store.AuthorAgent, Kind: store.KindText,
			Body: text, State: store.MessageShown})
		return err
	}}
}

// write gives a text of the user to an agent that works.
func write(ago int, task int64, text string) step {
	return step{ago, func(f *filler) error {
		if err := f.hook(task, text); err != nil {
			return err
		}
		return f.arrives(task, text)
	}}
}

// writeUncertain is write without a proof that the agent got the text.
func writeUncertain(ago int, task int64, text string) step {
	return step{ago, func(f *filler) error {
		if err := f.hook(task, text); err != nil {
			return err
		}
		d, err := f.store.Unresolved(f.ctx, f.agents[task].RunID)
		if err != nil {
			return err
		}
		return f.store.MarkUncertain(f.ctx, d.ID)
	}}
}

func plainText(m store.Message, _ string) (string, bool) { return m.Body, true }

func (f *filler) hook(task int64, text string) error {
	if _, err := f.store.SendText(f.ctx, "", task, text, nil); err != nil {
		return err
	}
	_, err := f.store.ClaimTool(f.ctx, f.agents[task], plainText)
	return err
}

// arrives is the proof in Claude's log that a hook has given it a text.
func (f *filler) arrives(task int64, text string) error {
	return f.store.RecordLog(f.ctx, f.agents[task].RunID, store.LogRead{HookTexts: []string{text}})
}

// waits sends a text of the user, to the router if task is 0, that cannot go now.
func waits(ago int, task int64, text, reason string) step {
	return step{ago, func(f *filler) error {
		id, err := f.store.SendText(f.ctx, "", task, text, nil)
		if err != nil {
			return err
		}
		return f.store.SetWaitReason(f.ctx, id, reason)
	}}
}

// autopilot answers the last question of a task, and the agent goes on.
func autopilot(ago int, task int64) step {
	return step{ago, func(f *filler) error {
		q, err := f.store.Question(f.ctx, f.asked[task])
		if err != nil {
			return err
		}
		if err := f.store.Answer(f.ctx, q.ID, store.AuthorAutopilot, q.Options[*q.Recommended]); err != nil {
			return err
		}
		d, err := f.store.ClaimWake(f.ctx, f.agents[task], plainText)
		if err != nil {
			return err
		}
		if err := f.arrives(task, d.Text); err != nil {
			return err
		}
		_, err = f.store.StartTurn(f.ctx, f.agents[task], d.Text, "prompt")
		return err
	}}
}

// overtaken answers the last question of a task too late: the agent asks the next one, and the answer is not sent.
func overtaken(ago int, task int64, answer, next string, options ...string) step {
	return step{ago, func(f *filler) error {
		if err := f.store.Answer(f.ctx, f.asked[task], store.AuthorUser, answer); err != nil {
			return err
		}
		if err := f.need(task, store.Question{Source: store.SourceNeed, Text: next, Options: options, Recommended: &first}); err != nil {
			return err
		}
		if _, err := f.store.ClaimPaste(f.ctx, f.agents[task].RunID); !errors.Is(err, store.ErrNoMessage) {
			return fmt.Errorf("the late answer was not stopped: %w", err)
		}
		return nil
	}}
}

// unproven answers the last question of a task, but nothing shows that the agent got the answer.
func unproven(ago int, task int64, text string) step {
	return step{ago, func(f *filler) error {
		if err := f.store.Answer(f.ctx, f.asked[task], store.AuthorUser, text); err != nil {
			return err
		}
		d, err := f.paste(f.agents[task])
		if err != nil {
			return err
		}
		return f.store.MarkUncertain(f.ctx, d.ID)
	}}
}

// silent lets the agent of a task stop with last words that the user must judge.
func silent(ago int, task int64, words string) step {
	return step{ago, func(f *filler) error {
		if _, err := f.store.StartTurn(f.ctx, f.agents[task], "go on", "prompt"); err != nil {
			return err
		}
		return f.need(task, store.Question{Source: store.SourceSilence, Text: words})
	}}
}

// failedStart gives a closed task a text, but no new session opens.
func failedStart(ago int, task int64, text string) step {
	return step{ago, func(f *filler) error {
		if _, err := f.store.SendText(f.ctx, "", task, text, nil); err != nil {
			return err
		}
		run, err := f.store.StartRun(f.ctx, task)
		if err != nil {
			return err
		}
		return f.store.EndStart(f.ctx, run, "The session could not be opened: agterm does not answer.")
	}}
}

// question lets the router ask the agent of a task, which has not replied yet.
func question(ago int, task int64, text, ask string) step {
	return step{ago, func(f *filler) error {
		return f.route(text, nil, func(id int64) error {
			r, err := f.store.Ask(f.ctx, f.router, id, task, ask)
			if err != nil {
				return err
			}
			return f.store.SetWaitReason(f.ctx, r.Message, "The agent is not listening.")
		})
	}}
}

// unfinished lets the router start a task from the first part of a text with an image, and forget the rest.
func unfinished(ago int, project, title, part, rest string) step {
	return step{ago, func(f *filler) error {
		picture, err := f.picture("code-example.png")
		if err != nil {
			return err
		}
		id, err := f.store.AddAttachment(f.ctx, picture.Name, picture.MIME, picture.Path)
		if err != nil {
			return err
		}
		return f.route(part+rest, []int64{id}, func(id int64) error {
			return f.create(id, project, title, part, &part, "Task #7 changes the same pages.")
		})
	}}
}

// pull lets the agent of a task create a pull request, with what GitHub says about it.
func pull(ago int, task int64, status store.PullStatus, url string) step {
	return step{ago, func(f *filler) error {
		if _, err := f.store.AddPull(f.ctx, f.agents[task], url); err != nil {
			return err
		}
		pulls, err := f.store.DuePulls(f.ctx, 0)
		if err != nil {
			return err
		}
		if status.State != store.PullOpen {
			status.ClosedAt = time.Now().UnixMilli()
		}
		return f.store.SavePull(f.ctx, pulls[0].ID, status, "")
	}}
}

// confirm is the user's click on Done.
func confirm(ago int, task int64) step {
	return step{ago, func(f *filler) error {
		t, err := f.store.Task(f.ctx, task)
		if err != nil {
			return err
		}
		return f.store.Confirm(f.ctx, task, t.FinishedAt)
	}}
}

// finish ends a task that the user confirms at once, as the hub does: its session closes.
func finish(ago int, task int64, kind store.ResultKind, result string) step {
	return step{ago, func(f *filler) error {
		c := f.agents[task]
		if err := f.store.Finish(f.ctx, c, result, kind); err != nil {
			return err
		}
		if err := confirm(ago, task).do(f); err != nil {
			return err
		}
		if err := f.end(c); err != nil {
			return err
		}
		return f.store.ForgetSession(f.ctx, task, "session-"+c.RunID)
	}}
}

// finishDone ends a task that its agent marks as done itself. Its session closes.
func finishDone(ago int, task int64, result string) step {
	return step{ago, func(f *filler) error {
		c := f.agents[task]
		if err := f.store.FinishWith(f.ctx, c, result, store.ResultGood, nil, store.FinishOptions{Done: true}); err != nil {
			return err
		}
		if err := f.end(c); err != nil {
			return err
		}
		return f.store.ForgetSession(f.ctx, task, "session-"+c.RunID)
	}}
}

// finishOn ends a task whose work is on a branch. Its session stays open, and the user has not checked it yet.
func finishOn(ago int, task int64, branch store.Branch, result string) step {
	return step{ago, func(f *filler) error {
		return f.store.FinishOn(f.ctx, f.agents[task], result, store.ResultGood, &branch)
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
