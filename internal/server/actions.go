package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/images"
	"github.com/asphodel-labs/taskhub/internal/store"
	"github.com/asphodel-labs/taskhub/internal/webrev"
)

const (
	maxName = 200 // characters in the name of an image
	maxKey  = 100

	agtermTimeout = 5 * time.Second

	// stopAgain is how long a second Stop for the same turn does nothing. Claude Code opens a menu after
	// two quick presses of Esc.
	stopAgain = 3 * time.Second

	reasonClosed = "You closed the session."
)

// turn names a turn of an agent.
type turn struct {
	run string
	no  int64
}

func (s *Server) send(r *http.Request) (any, error) {
	var in struct {
		Key    string  `json:"key"` // random, new for each text; a repeated request has the same
		Task   int64   `json:"task"`
		Text   string  `json:"text"`
		Images []int64 `json:"images"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Key == "" || len(in.Key) > maxKey {
		return nil, status(http.StatusBadRequest, "the key of the text is missing or too long")
	}
	id, err := s.Store.SendText(r.Context(), in.Key, in.Task, in.Text, in.Images)
	if err != nil {
		return nil, err
	}
	s.Wake()
	return map[string]int64{"id": id}, nil
}

func (s *Server) answer(r *http.Request) (any, error) {
	var in struct {
		Text string `json:"text"`
	}
	id, err := decodeFor(r, &in)
	if err != nil {
		return nil, err
	}
	q, err := s.Store.Question(r.Context(), id)
	if err != nil {
		return nil, err
	}
	page, pageErr := s.Store.WebPage(r.Context(), id)
	switch {
	case q.Pane != "":
		err = s.answerDialog(r, q, in.Text)
	case pageErr == nil:
		err = s.answerPage(r, q, page, in.Text)
	case errors.Is(pageErr, store.ErrNotFound):
		err = s.Store.Answer(r.Context(), id, store.AuthorUser, in.Text)
	default:
		return nil, pageErr
	}
	if errors.Is(err, store.ErrQuestionClosed) {
		return nil, s.outdated(r, q.TaskID, err)
	}
	return nil, s.wakeAfter(err)
}

// answerPage gives the user's answer to the webrev that waits in the session of an agent, and then saves it. The question
// stays open if agterm refuses.
func (s *Server) answerPage(r *http.Request, q store.Question, page store.WebPage, text string) error {
	closed := fmt.Errorf("question %d: %w", q.ID, store.ErrQuestionClosed)
	if q.State != store.QuestionOpen {
		return closed
	}
	d, err := s.Store.Document(r.Context(), q.ID)
	if err != nil {
		return err
	}
	words := "" // for the whole file
	if text != store.AnswerSubmit && text != store.AnswerCancel && (text != "" || len(d.Notes) == 0) {
		if words, err = store.CleanText(text); err != nil {
			return err
		}
	}
	run, err := s.Store.Run(r.Context(), q.RunID)
	if err != nil {
		return err
	}
	ctx, cancel := agtermContext(r)
	defer cancel()
	tree, err := s.Window.Tree(ctx)
	if err != nil {
		return s.agtermFailed(err)
	}
	session, _ := tree.Local(run.SessionID)
	// submit cannot name a page, so another one could get the answer
	if !slices.ContainsFunc(session.Pages, func(p agterm.Page) bool { return p.ID == page.ID }) {
		return errors.Join(s.Store.CloseQuestion(ctx, q.ID), closed)
	}
	if text == store.AnswerCancel {
		err = s.Window.ClosePage(ctx, run.SessionID, page.Pane)
	} else {
		err = s.Window.SubmitPage(ctx, run.SessionID, page.Pane, webrev.Notes(page.Path, words, d.Notes))
	}
	if err != nil {
		return s.agtermFailed(err)
	}
	return s.Store.Answer(ctx, q.ID, store.AuthorUser, text)
}

// answerDialog gives an answer to the second agent, if its screen still shows the question. It presses Return if the
// answer is the chosen line, and its digit otherwise: Codex only chooses "Trust and continue" at its digit.
// The answer is saved first, so that two clicks press one key. If the key does not work, the engine finds the dialog
// again and asks again.
func (s *Server) answerDialog(r *http.Request, q store.Question, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, err := s.Store.Run(r.Context(), q.RunID)
	if err != nil {
		return err
	}
	ctx, cancel := agtermContext(r)
	defer cancel()
	screen, err := s.Window.ReadText(ctx, run.SessionID, q.Pane)
	if err != nil {
		return s.agtermFailed(err)
	}
	dialog, _ := agterm.ReadDialog(screen)
	if !dialog.Equal(agterm.Dialog{Text: strings.TrimPrefix(q.Text, store.SecondAsks), Options: q.Options}) {
		s.Wake()
		return fmt.Errorf("question %d: %w", q.ID, store.ErrQuestionClosed)
	}
	if err := s.Store.Answer(r.Context(), q.ID, store.AuthorUser, text); err != nil {
		return err
	}
	number := slices.Index(q.Options, text) + 1
	if number == dialog.Chosen {
		return s.agtermFailed(s.Window.PressReturn(ctx, run.SessionID, q.Pane))
	}
	return s.agtermFailed(s.Window.PressDigit(ctx, run.SessionID, q.Pane, number))
}

// outdated tells the page which question the task asks now, so that the user's words can wait there.
func (s *Server) outdated(r *http.Request, taskID int64, refused error) error {
	current, err := s.Store.CurrentQuestion(r.Context(), taskID)
	if err != nil {
		return err
	}
	p := problem{code: http.StatusConflict, text: refused.Error()}
	if current != nil {
		task, err := s.Store.Task(r.Context(), taskID)
		if err != nil {
			return err
		}
		question, err := s.questionJSON(*current, task.ProjectPath)
		if err != nil {
			return err
		}
		p.question = &question
	}
	return p
}

// document gives the document of a question to the page, also after the question is closed.
func (s *Server) document(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	d, err := s.Store.Document(r.Context(), id)
	if err != nil {
		return nil, err
	}
	q, err := s.Store.Question(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if q.AnsweredBy == store.AuthorAutopilot { // it gave the recommended answers, and had no notes
		d.Notes = d.Recommended()
	}
	out := documentJSON{Name: d.Name, Kind: d.Kind, Notes: d.Notes, Open: q.State == store.QuestionOpen, Questions: []placeJSON{}}
	for _, one := range d.Questions {
		text, err := toHTML(one.Text, folder{}) // without links to files, as in the document
		if err != nil {
			return nil, err
		}
		about, err := excerptHTML(d, one.From, one.To)
		if err != nil {
			return nil, err
		}
		out.Questions = append(out.Questions, placeJSON{one.From, one.To, one.Text, text, about, one.Options, one.Recommended})
	}
	if out.HTML, err = documentHTML(d); err != nil {
		return nil, err
	}
	out.NotesText, err = d.NotesText()
	return out, err
}

// saveNotes takes all notes of a page, see store.NotesSave, and answers with those that the hub has now.
func (s *Server) saveNotes(r *http.Request) (any, error) {
	var in struct {
		Page   string       `json:"page"`
		Number int64        `json:"number"`
		Seen   int64        `json:"seen"`
		Was    []store.Note `json:"was"`
		Notes  []store.Note `json:"notes"`
	}
	id, err := decodeFor(r, &in)
	if err != nil {
		return nil, err
	}
	if in.Page == "" || len(in.Page) > maxKey || in.Number < 1 || in.Was == nil || in.Notes == nil {
		return nil, status(http.StatusBadRequest, "the notes are incomplete")
	}
	notes, err := s.Store.SaveNotes(r.Context(), id, store.NotesSave(in))
	if err == nil {
		s.Wake()
		return struct {
			Notes []store.Note `json:"notes"`
		}{append([]store.Note{}, notes...)}, nil
	}
	if !errors.Is(err, store.ErrQuestionClosed) {
		return nil, err
	}
	d, readErr := s.Store.Document(r.Context(), id)
	if readErr != nil {
		return nil, readErr
	}
	d.Notes = notes
	text, textErr := d.NotesText()
	if textErr != nil {
		return nil, textErr
	}
	return nil, problem{code: http.StatusConflict, text: err.Error(), notesText: text}
}

func (s *Server) hold(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	if _, err := s.Store.Question(r.Context(), id); err != nil {
		return nil, err
	}
	return nil, s.wakeAfter(s.Store.Hold(r.Context(), id))
}

func (s *Server) sendOffer(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.wakeAfter(s.Store.SendOffer(r.Context(), id))
}

func (s *Server) dismissOffer(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.wakeAfter(s.Store.DismissOffer(r.Context(), id))
}

// resend handles two buttons. Resend is for a text that may not have been read, Send again for one that
// the router did not finish. A click on one must not count as the other: the text can have been read since.
func (s *Server) resend(r *http.Request) (any, error) {
	var in struct {
		Delivery   int64 `json:"delivery"`
		Unfinished bool  `json:"unfinished"` // Send again
	}
	id, err := s.decodeForMessage(r, &in)
	if err != nil {
		return nil, err
	}
	if in.Unfinished {
		return nil, s.wakeAfter(s.Store.SendAgain(r.Context(), id, in.Delivery))
	}
	return nil, s.wakeAfter(s.Store.Resend(r.Context(), id, in.Delivery))
}

type deliveryIn struct {
	Delivery int64 `json:"delivery"`
}

func (s *Server) arrived(r *http.Request) (any, error) {
	var in deliveryIn
	id, err := s.decodeForMessage(r, &in)
	if err != nil {
		return nil, err
	}
	return nil, s.wakeAfter(s.Store.Arrived(r.Context(), id, in.Delivery))
}

func (s *Server) discard(r *http.Request) (any, error) {
	var in deliveryIn
	id, err := s.decodeForMessage(r, &in)
	if err != nil {
		return nil, err
	}
	return nil, s.wakeAfter(s.Store.Discard(r.Context(), id, in.Delivery))
}

// unblock gives up a text that may not have been read, also one that could be sent again.
func (s *Server) unblock(r *http.Request) (any, error) {
	var in deliveryIn
	id, err := s.decodeForMessage(r, &in)
	if err != nil {
		return nil, err
	}
	return nil, s.wakeAfter(s.Store.Unblock(r.Context(), id, in.Delivery))
}

func (s *Server) dismiss(r *http.Request) (any, error) {
	var in deliveryIn
	id, err := s.decodeForMessage(r, &in)
	if err != nil {
		return nil, err
	}
	return nil, s.Store.Dismiss(r.Context(), id, in.Delivery)
}

type autopilotIn struct {
	On *bool `json:"on"`
}

func (s *Server) hubAutopilot(r *http.Request) (any, error) {
	var in autopilotIn
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return nil, s.setAutopilot(r, 0, in)
}

func (s *Server) taskAutopilot(r *http.Request) (any, error) {
	var in autopilotIn
	id, err := decodeFor(r, &in)
	if err != nil {
		return nil, err
	}
	return nil, s.setAutopilot(r, id, in)
}

// snooze hides a task until a time, or brings it back if that is 0.
func (s *Server) snooze(r *http.Request) (any, error) {
	var in struct {
		Until *int64 `json:"until"`
	}
	id, err := decodeFor(r, &in)
	if err != nil {
		return nil, err
	}
	if in.Until == nil || *in.Until != 0 && *in.Until <= time.Now().UnixMilli() {
		return nil, status(http.StatusBadRequest, `"until" must be a time to come, or 0`)
	}
	return nil, s.Store.Snooze(r.Context(), id, *in.Until)
}

// setFollow switches on or off that the agent of a task hears of changes in its pull requests.
func (s *Server) setFollow(r *http.Request) (any, error) {
	var in struct {
		On *bool `json:"on"`
	}
	id, err := decodeFor(r, &in)
	if err != nil {
		return nil, err
	}
	if in.On == nil {
		return nil, status(http.StatusBadRequest, `"on" is missing`)
	}
	return nil, s.Store.SetFollow(r.Context(), id, *in.On)
}

func (s *Server) setAutopilot(r *http.Request, taskID int64, in autopilotIn) error {
	if in.On == nil {
		return status(http.StatusBadRequest, `"on" is missing`)
	}
	return s.wakeAfter(s.Store.SetAutopilot(r.Context(), taskID, *in.On))
}

func (s *Server) draft(r *http.Request) (any, error) {
	var in struct {
		Text     string `json:"text"`
		Question int64  `json:"question"` // open when the user began the text, 0 for none
	}
	id, err := decodeFor(r, &in)
	if err != nil {
		return nil, err
	}
	return nil, s.Store.SetDraft(r.Context(), id, in.Text, in.Question)
}

func (s *Server) chatDraft(r *http.Request) (any, error) {
	var in struct {
		Text string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return nil, s.Store.SetDraft(r.Context(), 0, in.Text, 0)
}

func (s *Server) confirm(r *http.Request) (any, error) {
	var in struct {
		FinishedAt int64 `json:"finished_at"` // of the result that the page showed
	}
	id, err := decodeFor(r, &in)
	if err != nil {
		return nil, err
	}
	return nil, s.wakeAfter(s.Store.Confirm(r.Context(), id, in.FinishedAt))
}

func (s *Server) markChatRead(r *http.Request) (any, error) {
	var in struct {
		Message int64 `json:"message"` // the last one that the page showed
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return nil, s.Store.MarkChatRead(r.Context(), in.Message)
}

func (s *Server) open(r *http.Request) (any, error) {
	id, err := s.taskID(r)
	if err != nil {
		return nil, err
	}
	session, err := s.Store.OpenSession(r.Context(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := agtermContext(r)
	defer cancel()
	err = s.Window.Select(ctx, session)
	if errors.Is(err, agterm.ErrNoSession) {
		return nil, errors.Join(s.Store.ForgetSession(r.Context(), id, session), fmt.Errorf("task %d: %w", id, store.ErrNoOpenSession))
	}
	return nil, s.agtermFailed(err)
}

// stop presses Esc in the pane of the task's agent, if it still works on the turn that the page showed.
// The second agent goes on.
func (s *Server) stop(r *http.Request) (any, error) {
	var in struct {
		Run    string `json:"run"`
		TurnNo int64  `json:"turn_no"`
	}
	id, err := s.decodeForTask(r, &in)
	if err != nil {
		return nil, err
	}
	s.mu.Lock() // also while agterm works: of two requests only one may press Esc
	defer s.mu.Unlock()
	run, err := s.Store.Run(r.Context(), in.Run)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if run.TaskID != id || run.State != store.RunActive || run.Turn != store.TurnBusy || run.TurnNo != in.TurnNo {
		return nil, fmt.Errorf("task %d: %w", id, store.ErrChanged)
	}
	maps.DeleteFunc(s.stops, func(_ turn, at time.Time) bool { return time.Since(at) >= stopAgain })
	this := turn{run.ID, run.TurnNo}
	if _, pressed := s.stops[this]; pressed {
		return nil, nil
	}
	ctx, cancel := agtermContext(r)
	defer cancel()
	err = s.Window.SendEsc(ctx, run.SessionID, run.PaneID)
	if !errors.Is(err, agterm.ErrRefused) && !errors.Is(err, agterm.ErrNoSession) {
		s.stops[this] = time.Now() // also after a failure: Esc can have been pressed before it
	}
	return nil, s.agtermFailed(err)
}

// seenIn is what the page showed about the task.
type seenIn struct {
	Run    string          `json:"run"`
	Turn   store.Turn      `json:"turn"`
	TurnNo int64           `json:"turn_no"`
	State  store.TaskState `json:"state"`
}

func (in seenIn) seen() store.Seen {
	return store.Seen{RunID: in.Run, Turn: in.Turn, TurnNo: in.TurnNo, State: in.State}
}

func (s *Server) restart(r *http.Request) (any, error) {
	var in seenIn
	id, err := s.decodeForTask(r, &in)
	if err != nil {
		return nil, err
	}
	return nil, s.wakeAfter(s.Store.RestartTask(r.Context(), id, in.seen()))
}

// close ends the task's run, if it is still active, and then closes its session, as the engine does. If
// agterm fails, the session stays open and the user can click again.
func (s *Server) close(r *http.Request) (any, error) {
	var in seenIn
	id, err := s.decodeForTask(r, &in)
	if err != nil {
		return nil, err
	}
	session, err := s.endForClose(r, id, in.seen())
	if err != nil {
		return nil, err
	}
	s.Wake()
	ctx, cancel := agtermContext(r)
	defer cancel()
	if err := s.Window.Close(ctx, session); err != nil && !errors.Is(err, agterm.ErrNoSession) {
		return nil, s.agtermFailed(err)
	}
	return nil, s.Store.ForgetSession(ctx, id, session)
}

// endForClose is claudelog.End for a click. A log that cannot be read does not keep the session open.
func (s *Server) endForClose(r *http.Request, taskID int64, seen store.Seen) (session string, err error) {
	for {
		run, err := s.Store.Run(r.Context(), seen.RunID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
		log, readErr := claudelog.Read(run)
		session, err := s.Store.CloseTask(r.Context(), taskID, seen, reasonClosed, log)
		if errors.Is(err, store.ErrLogMoved) {
			continue
		}
		if err == nil && readErr != nil {
			s.Report(fmt.Errorf("close task %d: %w", taskID, readErr))
		}
		return session, err
	}
}

// upload saves an image, which waits until a text names it. The body is the image; "name" in the query is
// only for display.
func (s *Server) upload(r *http.Request) (any, error) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, fmt.Errorf("read the image: %w", err)
	}
	image, err := images.Save(s.DataDir, displayName(r.URL.Query().Get("name")), data)
	if err != nil {
		return nil, err
	}
	id, err := s.Store.AddAttachment(r.Context(), image.Name, image.MIME, image.Path)
	if err != nil {
		return nil, errors.Join(err, os.Remove(image.Path))
	}
	return s.imageJSON(id, image.Name), nil
}

func displayName(name string) string {
	name = strings.ToValidUTF8(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, name), "")
	if runes := []rune(name); len(runes) > maxName {
		name = string(runes[:maxName])
	}
	if name == "" {
		return "image"
	}
	return name
}

// attachment gives an image to the browser. The request names it by its number; the path of the file
// comes from the database.
func (s *Server) attachment(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("hub") != s.Hub.Name {
		s.fail(w, errOtherHub)
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	image, err := s.Store.Attachment(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	f, err := os.Open(image.Path)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", image.MIME)
	http.ServeContent(w, r, "", time.Time{}, f)
}

// wakeAfter starts a pass of the engine after a change.
func (s *Server) wakeAfter(err error) error {
	if err == nil {
		s.Wake()
	}
	return err
}

// agtermContext limits the time of a command to agterm. The command goes on if the page does not wait for it.
func agtermContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), agtermTimeout)
}

// agtermFailed hides the details of agterm's answer from the page.
func (s *Server) agtermFailed(err error) error {
	if err == nil {
		return nil
	}
	s.Report(err)
	return status(http.StatusBadGateway, "agterm did not do this, see the hub's log")
}

func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	err := d.Decode(v)
	var tooLarge *http.MaxBytesError
	if err != nil && !errors.As(err, &tooLarge) {
		return status(http.StatusBadRequest, "the request cannot be read: "+err.Error())
	}
	return err
}

// decodeFor reads the number in the address and the body.
func decodeFor(r *http.Request, v any) (int64, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, err
	}
	return id, decode(r, v)
}

// decodeForTask is decodeFor for a task that exists.
func (s *Server) decodeForTask(r *http.Request, v any) (int64, error) {
	id, err := s.taskID(r)
	if err != nil {
		return 0, err
	}
	return id, decode(r, v)
}

// decodeForMessage is decodeFor for a message that exists.
func (s *Server) decodeForMessage(r *http.Request, v any) (int64, error) {
	id, err := decodeFor(r, v)
	if err != nil {
		return 0, err
	}
	_, err = s.Store.Message(r.Context(), id)
	return id, err
}

func (s *Server) taskID(r *http.Request) (int64, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, err
	}
	_, err = s.Store.Task(r.Context(), id)
	return id, err
}

// pathID returns the number in the address. 0 would mean the whole hub or the router in the store.
func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, status(http.StatusNotFound, "there is no such number")
	}
	return id, nil
}
