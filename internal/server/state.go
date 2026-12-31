package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// Times in all answers are Unix milliseconds, 0 if not set.

type stateJSON struct {
	Title string `json:"title"`
	// Now is when the state was read. The page counts on from here: waited_ms and left_waited_ms of a task
	// that waits for the user, or is closed, grow with the time, and those of another one stay.
	Now       int64 `json:"now"`
	Autopilot bool  `json:"autopilot"`
	// Correction multiplies left_min of each task.
	Correction float64       `json:"correction"`
	Counts     countsJSON    `json:"counts"`
	Tasks      []taskJSON    `json:"tasks"`
	Journal    []journalJSON `json:"journal"`
	Chat       []entryJSON   `json:"chat"`
	ChatRead   int64         `json:"chat_read"` // the last message in Chat that the user has seen
	Pulls      []pullJSON    `json:"pulls"`     // open, or closed within the last day; also those of the user without a task
	Inbox      inboxJSON     `json:"inbox"`
	Forms      []formJSON    `json:"forms"`      // of new tasks, each waits for the user
	ChatDraft  string        `json:"chat_draft"` // typed for the router and not sent
}

type countsJSON struct {
	NeedYou int `json:"need_you"` // tasks that are not snoozed, and forms, that wait for the user
	Open    int `json:"open"`
}

type taskJSON struct {
	ID          int64            `json:"id"`
	Title       string           `json:"title"`
	Project     string           `json:"project"` // relative to the hub's root
	State       store.TaskState  `json:"state"`
	NeedsYou    bool             `json:"needs_you"`
	Stage       string           `json:"stage"`
	Phrase      string           `json:"phrase"`
	WaitUntil   int64            `json:"wait_until"`    // when the hub wakes the agent that waits, 0 for no time
	Snoozed     int64            `json:"snoozed_until"` // 0 or a past time if the task is not snoozed
	Steps       []string         `json:"steps"`
	StepsDone   int              `json:"steps_done"`
	LeftMin     *int64           `json:"left_min"` // as the agent said, null without an estimate
	LeftAt      int64            `json:"left_at"`
	Autopilot   bool             `json:"autopilot"`
	Follows     bool             `json:"follows"` // it has a pull request that its agent can follow
	Follow      bool             `json:"follow"`  // the switch for that
	Result      string           `json:"result"`
	ResultHTML  string           `json:"result_html"`
	ResultKind  store.ResultKind `json:"result_kind"`
	ToCheck     bool             `json:"to_check"`      // nobody has confirmed the result yet
	DoneByAgent bool             `json:"done_by_agent"` // the agent marked the task as done, and not the user
	Draft       string           `json:"draft"`
	DraftFor    int64            `json:"draft_question"` // open when the user began the draft, 0 for none
	CreatedAt   int64            `json:"created_at"`
	FinishedAt  int64            `json:"finished_at"`
	DoneAt      int64            `json:"done_at"`        // when the result was confirmed, or finished_at before that
	ClosedAt    int64            `json:"closed_at"`      // also set for a lost task, and for a review that waits
	WaitedMS    int64            `json:"waited_ms"`      // nobody worked on the task
	LeftWaited  int64            `json:"left_waited_ms"` // the part of it since left_at
	WaitingText int              `json:"waiting_texts"`
	Run         runJSON          `json:"run"`
	Questions   []questionJSON   `json:"questions"`
	Offers      []offerJSON      `json:"offers"`
	Pulls       []pullJSON       `json:"pulls"`
	Reviewed    *pullJSON        `json:"reviewed"`  // the pull request that a review is about, null if it is not known
	Branch      *branchJSON      `json:"branch"`    // null if nothing is left to merge or push
	Review      bool             `json:"review"`    // started with "Start review" in the inbox
	Worktrees   []worktreeJSON   `json:"worktrees"` // that the hub did not remove after the task was confirmed
}

// runJSON is the last run of a task. A click on Stop, Start again or Close names it.
type runJSON struct {
	ID      string         `json:"id"`
	State   store.RunState `json:"state"` // empty if there was none
	Turn    store.Turn     `json:"turn"`
	TurnNo  int64          `json:"turn_no"`
	Session bool           `json:"session"` // agterm may still have the session
}

type questionJSON struct {
	ID          int64        `json:"id"`
	Source      store.Source `json:"source"`
	Text        string       `json:"text"`
	HTML        string       `json:"html"`
	Options     []string     `json:"options"`
	Recommended *int         `json:"recommended"`
	AutoAt      int64        `json:"auto_at"` // when autopilot answers, 0 if it does not
	Held        bool         `json:"held"`
	OpenedAt    int64        `json:"opened_at"`
	Document    string       `json:"document"` // the name of the document to review, empty if there is none
	Notes       int          `json:"notes"`    // the number of saved notes on it
	Asked       int          `json:"asked"`    // the number of questions in it
	Replied     int          `json:"replied"`  // how many of these have a saved answer
	Saves       int64        `json:"saves"`    // grows with each save of notes on it
	Second      bool         `json:"second"`   // the second agent asks it on its screen
	Review      string       `json:"review"`   // the name of the review of agterm that answers it, empty if there is none. The numbers above are then of that one
}

type documentJSON struct {
	Name      string             `json:"name"`
	Kind      store.DocumentKind `json:"kind"`
	HTML      string             `json:"html"` // safe
	Notes     []store.Note       `json:"notes"`
	NotesText string             `json:"notes_text"` // the notes as the agent gets them
	Open      bool               `json:"open"`       // the question still waits for an answer
	Questions []placeJSON        `json:"questions"`
}

// placeJSON is a question of the agent about some lines of a document.
type placeJSON struct {
	From        int      `json:"from"`
	To          int      `json:"to"`
	Text        string   `json:"text"`
	HTML        string   `json:"html"`  // safe
	About       string   `json:"about"` // the lines, safe
	Options     []string `json:"options"`
	Recommended *int     `json:"recommended"`
}

type offerJSON struct {
	ID        int64  `json:"id"`
	MessageID int64  `json:"message"`
	Text      string `json:"text"`
}

type journalJSON struct {
	ID     int64        `json:"id"`
	Task   int64        `json:"task"`
	Author store.Author `json:"author"`
	Kind   store.Kind   `json:"kind"`
	Text   string       `json:"text"`
	At     int64        `json:"at"`
	// NotSent says that the agent never got this answer.
	NotSent bool `json:"not_sent"`
}

// entryJSON is a message in a conversation or in Chat. The page must show Text as text; HTML is safe, and
// set only for what an agent wrote.
type entryJSON struct {
	ID        int64              `json:"id"`
	Task      int64              `json:"task"`
	Recipient store.Recipient    `json:"recipient"`
	Author    store.Author       `json:"author"`
	Kind      store.Kind         `json:"kind"`
	Text      string             `json:"text"`
	HTML      string             `json:"html"`
	At        int64              `json:"at"`
	State     store.MessageState `json:"state"`
	Reason    string             `json:"reason"` // why it waits or was not sent
	Images    []imageJSON        `json:"images"`
	Question  int64              `json:"question"`
	Document  string             `json:"document"`     // the name of the document that the question is about
	Unsent    int                `json:"unsent_notes"` // saved notes on it, if the question closed without an answer
	Asked     int                `json:"asked"`        // the number of questions in it
	Answered  bool               `json:"answered"`     // the user answered the question about it, with the saved notes
	Offer     int64              `json:"offer"`
	Source    int64              `json:"source"`      // the message that this one belongs to
	Whole     string             `json:"source_text"` // the user's whole message, if Text is only a part of it

	Delivery   int64        `json:"delivery"`    // each button below sends it
	Resending  bool         `json:"resending"`   // the user clicked Resend
	MayResend  bool         `json:"may_resend"`  // Resend
	MayArrive  bool         `json:"may_arrive"`  // "It arrived"
	MayDiscard bool         `json:"may_discard"` // Discard
	HoldsUp    bool         `json:"holds_up"`    // other texts wait until the user decides about this one
	Discarded  bool         `json:"discarded"`   // unsent, but it may have been read
	Unfinished bool         `json:"unfinished"`  // Send again and Dismiss
	Handled    string       `json:"handled"`     // empty while the router has not finished with it
	WaitsFor   []int64      `json:"waits_for"`   // tasks whose reply is missing; Dismiss
	Actions    []actionJSON `json:"actions"`     // what the router did for it
}

type imageJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type actionJSON struct {
	Action string          `json:"action"`
	Target string          `json:"target"` // a task's number, or a project
	Text   string          `json:"text"`
	Result json.RawMessage `json:"result"`
	Lost   bool            `json:"lost"`
}

func (s *Server) state(r *http.Request) (any, string, error) {
	p, revision, err := s.Store.Page(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		return nil, "", err
	}
	out := stateJSON{Title: s.Hub.Title, Now: p.Now, Autopilot: p.Autopilot, Correction: p.Correction, ChatRead: p.ChatRead, ChatDraft: p.ChatDraft,
		Tasks: []taskJSON{}, Journal: []journalJSON{}, Pulls: s.openPullsJSON(p), Inbox: s.inboxJSON(p.Inbox), Forms: s.formsJSON(p.Forms)}
	out.Counts.NeedYou = len(p.Forms)
	for _, card := range p.Tasks {
		task, err := s.taskJSON(card)
		if err != nil {
			return nil, "", err
		}
		if task.NeedsYou && !card.Snoozed(p.Now) {
			out.Counts.NeedYou++
		}
		switch card.State {
		case store.TaskNew, store.TaskOpening, store.TaskRunning:
			out.Counts.Open++
		}
		out.Tasks = append(out.Tasks, task)
	}
	for _, m := range p.Journal {
		out.Journal = append(out.Journal, journalJSON{ID: m.ID, Task: m.TaskID, Author: m.Author, Kind: m.Kind, Text: m.Body, At: m.CreatedAt,
			NotSent: m.State == store.MessageUnsent && !m.Discarded()})
	}
	out.Chat, err = s.entriesJSON(p.Chat, s.Hub.Root)
	return out, etag(revision, p.Until), err
}

func (s *Server) task(r *http.Request) (any, string, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, "", err
	}
	card, entries, now, revision, err := s.Store.Conversation(r.Context(), id)
	if err != nil {
		return nil, "", err
	}
	out := struct {
		Now      int64       `json:"now"` // as in the state
		Task     taskJSON    `json:"task"`
		Messages []entryJSON `json:"messages"`
	}{Now: now}
	if out.Task, err = s.taskJSON(card); err != nil {
		return nil, "", err
	}
	out.Messages, err = s.entriesJSON(entries, card.ProjectPath)
	return out, etag(revision, 0), err
}

func (s *Server) taskJSON(c store.TaskCard) (taskJSON, error) {
	t := taskJSON{ID: c.ID, Title: c.Title, Project: s.project(c.ProjectPath), State: c.State, NeedsYou: c.NeedsUser(),
		Stage: c.Stage, Phrase: c.Phrase, WaitUntil: c.WaitUntil, Snoozed: c.SnoozedUntil, Steps: c.Steps, StepsDone: c.StepsDone, LeftMin: c.LeftMin, LeftAt: c.LeftAt,
		Autopilot: c.Autopilot, Follows: c.Follows, Follow: c.Follow, Result: c.Result, ResultKind: c.ResultKind, ToCheck: c.ToCheck, DoneByAgent: c.DoneByAgent, Draft: c.Draft, DraftFor: c.DraftQuestion,
		CreatedAt: c.CreatedAt, FinishedAt: c.FinishedAt, DoneAt: c.DoneAt, ClosedAt: c.ClosedAt, WaitedMS: c.Waited, LeftWaited: c.LeftWaited, WaitingText: c.Texts,
		Run:       runJSON{ID: c.Run.ID, State: c.Run.State, Turn: c.Run.Turn, TurnNo: c.Run.TurnNo, Session: c.Session},
		Questions: []questionJSON{}, Offers: []offerJSON{}, Pulls: s.pullsJSON(c.Pulls), Reviewed: s.reviewedJSON(c.Reviewed), Branch: branchOf(c.Branch), Worktrees: worktreesOf(c), Review: c.Review}
	var err error
	if t.ResultHTML, err = toHTML(c.Result, s.folder(c.ProjectPath)); err != nil {
		return t, err
	}
	for _, q := range c.Questions {
		question, err := s.questionJSON(q, c.ProjectPath)
		if err != nil {
			return t, err
		}
		t.Questions = append(t.Questions, question)
	}
	for _, o := range c.Offers {
		t.Offers = append(t.Offers, offerJSON(o))
	}
	return t, nil
}

func (s *Server) questionJSON(q store.Question, project string) (questionJSON, error) {
	text, err := toHTML(q.Text, s.folder(project))
	out := questionJSON{ID: q.ID, Source: q.Source, Text: q.Text, HTML: text, Options: q.Options, Recommended: q.Recommended,
		AutoAt: q.AutoAt, Held: q.Held, OpenedAt: q.OpenedAt, Document: q.DocumentName, Notes: q.Notes, Asked: q.Asked, Replied: q.Replied, Saves: q.Saves, Second: q.Pane != "", Review: q.CodeName}
	if q.Held {
		out.AutoAt = 0 // the engine ends the countdown in its next pass
	}
	return out, err
}

// entriesJSON makes the entries of a conversation. path is where the names of files in it start.
func (s *Server) entriesJSON(entries []store.Entry, path string) ([]entryJSON, error) {
	list := []entryJSON{}
	for _, e := range entries {
		out := entryJSON{ID: e.ID, Task: e.TaskID, Recipient: e.Recipient, Author: e.Author, Kind: e.Kind, Text: e.Body, At: e.CreatedAt,
			State: e.State, Reason: e.Reason, Images: []imageJSON{}, Question: e.QuestionID, Document: e.Document, Unsent: e.UnsentNotes, Asked: e.Asked, Answered: e.Answered, Offer: e.OfferID, Source: e.SourceID, Whole: e.Source,
			Delivery: e.Delivery, Resending: e.Resend, MayResend: e.MayResend, MayArrive: e.MayArrive, MayDiscard: e.MayDiscard, HoldsUp: e.HoldsUp, Discarded: e.Discarded(), Unfinished: e.Unfinished(), Handled: e.Handled,
			WaitsFor: append([]int64{}, e.WaitsFor...), Actions: []actionJSON{}}
		if e.Author == store.AuthorAgent || e.Author == store.AuthorRouter {
			var err error
			if out.HTML, err = toHTML(e.Body, s.folder(path)); err != nil {
				return nil, err
			}
		}
		for _, image := range e.Images {
			out.Images = append(out.Images, s.imageJSON(image.ID, image.Name))
		}
		for _, a := range e.Actions {
			target := a.Target
			if a.Action == "start" || a.Action == "propose" {
				target = s.project(target)
			}
			out.Actions = append(out.Actions, actionJSON{Action: a.Action, Target: target, Text: a.Text, Result: json.RawMessage(a.Result), Lost: a.Lost})
		}
		list = append(list, out)
	}
	return list, nil
}

// imageJSON holds an address with the hub's name, because an image element cannot send a header.
func (s *Server) imageJSON(id int64, name string) imageJSON {
	return imageJSON{ID: id, Name: name, URL: fmt.Sprintf("/attachments/%s/%d", s.Hub.Name, id)}
}

func (s *Server) folder(path string) folder { return folder{s.Hub, path} }

// project returns the name of a project, which is its path below the hub's root.
func (s *Server) project(path string) string {
	if name, err := filepath.Rel(s.Hub.Root, path); err == nil {
		return name
	}
	return filepath.Base(path)
}
