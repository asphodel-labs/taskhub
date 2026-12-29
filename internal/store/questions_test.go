package store

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func ask(t *testing.T, s *Store, c Caller, q Question) int64 {
	t.Helper()
	id, err := s.OpenQuestion(t.Context(), c, q)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func need(t *testing.T, s *Store, c Caller, options ...string) int64 {
	t.Helper()
	return ask(t, s, c, Question{Source: SourceNeed, Text: "q", Options: options})
}

func question(t *testing.T, s *Store, id int64) Question {
	t.Helper()
	q, err := s.Question(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func wantQuestion(t *testing.T, s *Store, id int64, want QuestionState) {
	t.Helper()
	if got := question(t, s, id); got.State != want || (got.ResolvedAt == 0) != (want == QuestionOpen) {
		t.Errorf("question %d = %s, resolved at %d, want %s", id, got.State, got.ResolvedAt, want)
	}
}

func lastMessage(t *testing.T, s *Store) Message {
	t.Helper()
	var id int64
	if err := s.db.QueryRowContext(t.Context(), `SELECT max(id) FROM messages`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return message(t, s, id)
}

// answered asks the user a question and returns the message with the answer.
func answered(t *testing.T, s *Store, c Caller, text string) int64 {
	t.Helper()
	if err := s.Answer(t.Context(), need(t, s, c), AuthorUser, text); err != nil {
		t.Fatal(err)
	}
	return lastMessage(t, s).ID
}

// offered puts an offer under task 1.
func offered(t *testing.T, s *Store) int64 {
	t.Helper()
	id, err := addTestOffer(t, s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addTestOffer(t *testing.T, s *Store) (id int64, err error) {
	t.Helper()
	source := queue(t, s, 0, "push it")
	err = s.write(t.Context(), func(tx *sql.Tx) error {
		id, err = addOffer(t.Context(), tx, 1, source, "push it")
		return err
	})
	return id, err
}

func offerSent(t *testing.T, s *Store) int64 {
	t.Helper()
	if err := s.SendOffer(t.Context(), offered(t, s)); err != nil {
		t.Fatal(err)
	}
	return lastMessage(t, s).ID
}

func wantOffer(t *testing.T, s *Store, id int64, want string) {
	t.Helper()
	var got string
	if err := s.db.QueryRowContext(t.Context(), `SELECT state FROM offers WHERE id = ?`, id).Scan(&got); err != nil || got != want {
		t.Errorf("offer %d = %q, %v, want %s", id, got, err, want)
	}
}

func TestQuestion(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	recommended := 1
	want := Question{Source: SourceNeed, Text: "Which?", Options: []string{"Red", "Blue (Recommended)"}, Recommended: &recommended}
	id := ask(t, s, c, want)
	got := question(t, s, id)
	if got.OpenedAt == 0 {
		t.Error("the question has no time")
	}
	got.OpenedAt = 0
	want.ID, want.TaskID, want.RunID, want.State = id, 1, c.RunID, QuestionOpen
	if !reflect.DeepEqual(got, want) {
		t.Errorf("question = %+v, want %+v", got, want)
	}
	if _, err := s.Question(t.Context(), 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown question: %v, want ErrNotFound", err)
	}
}

func TestAnswer(t *testing.T) {
	recommended := 0
	for _, tt := range []struct {
		name string
		by   Author
		text string
		want string
	}{
		{"recommended option", AuthorUser, "Blue (Recommended)", "Blue"},
		{"other option", AuthorUser, "Red", "Red"},
		{"own words", AuthorUser, "Green\r\nplease ", "Green\nplease"},
		{"autopilot", AuthorAutopilot, "Blue (Recommended)", "Blue"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			id := ask(t, s, c, Question{Source: SourceNeed, Text: "q", Options: []string{"Blue (Recommended)", "Red"}, Recommended: &recommended})
			if err := s.Answer(t.Context(), id, tt.by, tt.text); err != nil {
				t.Fatal(err)
			}
			wantQuestion(t, s, id, QuestionAnswered)
			if got := question(t, s, id); got.Answer != tt.want || got.AnsweredBy != tt.by {
				t.Errorf("question = %+v, want the answer %q", got, tt.want)
			}
			got := lastMessage(t, s)
			got.ID, got.CreatedAt = 0, 0
			want := Message{TaskID: 1, Recipient: ToTask, Author: tt.by, Kind: KindAnswer, Body: tt.want, QuestionID: id, IdleOnly: true, State: MessageQueued}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("message = %+v, want %+v", got, want)
			}
			before := revision(t, s)
			if err := s.Answer(t.Context(), id, AuthorUser, "Red"); !errors.Is(err, ErrQuestionClosed) {
				t.Errorf("second click: %v, want ErrQuestionClosed", err)
			}
			if got := revision(t, s); got != before {
				t.Error("the second click changed the database")
			}
		})
	}
}

func TestAnswerRefused(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	c := activeRun(t, s, newTask(t, s))
	recommended := 0
	held := ask(t, s, c, Question{Source: SourceNeed, Options: []string{"a (Recommended)"}, Recommended: &recommended})
	if err := s.Hold(ctx, held); err != nil {
		t.Fatal(err)
	}
	if err := s.Answer(ctx, held, AuthorAutopilot, "a (Recommended)"); !errors.Is(err, ErrNotForAutopilot) {
		t.Errorf("autopilot after a hold: %v, want ErrNotForAutopilot", err)
	}
	if err := s.Answer(ctx, held, AuthorUser, "!ls"); !errors.Is(err, ErrShellCommand) {
		t.Errorf("shell command: %v, want ErrShellCommand", err)
	}
	wantQuestion(t, s, held, QuestionOpen)

	plain := need(t, s, c, "a") // replaces the held one
	wantQuestion(t, s, held, QuestionClosed)
	if err := s.Answer(ctx, plain, AuthorAutopilot, "a"); !errors.Is(err, ErrNotForAutopilot) {
		t.Errorf("autopilot without a recommendation: %v, want ErrNotForAutopilot", err)
	}
	permission := ask(t, s, c, Question{Source: SourcePermission, Options: []string{"Yes", AnswerNo}})
	wantQuestion(t, s, plain, QuestionOpen) // a permission request replaces nothing
	if err := s.Answer(ctx, permission, AuthorAutopilot, "Yes"); !errors.Is(err, ErrNotForAutopilot) {
		t.Errorf("autopilot for a permission: %v, want ErrNotForAutopilot", err)
	}
	if err := s.Answer(ctx, permission, AuthorUser, "maybe"); !errors.Is(err, ErrOption) {
		t.Errorf("permission with own words: %v, want ErrOption", err)
	}
	mustExec(t, s, `INSERT INTO questions (id, task_id, run_id, source, text, opened_at) VALUES (50, 1, '`+c.RunID+`', 'router', 'q', 1)`)
	for _, id := range []int64{held, 50, 99} {
		if err := s.Answer(ctx, id, AuthorUser, "a"); !errors.Is(err, ErrQuestionClosed) {
			t.Errorf("answer to question %d: %v, want ErrQuestionClosed", id, err)
		}
	}
	if err := s.Hold(ctx, held); !errors.Is(err, ErrQuestionClosed) {
		t.Errorf("hold of a closed question: %v, want ErrQuestionClosed", err)
	}
}

func TestAutopilotAgainstClick(t *testing.T) {
	dir := t.TempDir()
	server, other := openBound(t, dir), open(t, dir)
	c := activeRun(t, server, newTask(t, server))
	recommended := 0
	for range 20 {
		id := ask(t, server, c, Question{Source: SourceNeed, Options: []string{"a", "b"}, Recommended: &recommended})
		var autopilot, click error
		atOnce(func() { autopilot = server.Answer(t.Context(), id, AuthorAutopilot, "a") },
			func() { click = other.Answer(t.Context(), id, AuthorUser, "b") })
		wantOneWinner(t, autopilot, click, ErrQuestionClosed)
		want := Message{Author: AuthorAutopilot, Body: "a"}
		if click == nil {
			want = Message{Author: AuthorUser, Body: "b"}
		}
		if got := lastMessage(t, server); got.QuestionID != id || got.Author != want.Author || got.Body != want.Body {
			t.Errorf("message = %+v, want %+v", got, want)
		}
	}
}

func TestOffer(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	c := startingRun(t, s, id)
	if _, err := addTestOffer(t, s); !errors.Is(err, ErrNoSession) {
		t.Errorf("offer before the start: %v, want ErrNoSession", err)
	}
	bind(t, s, c)
	offer := offered(t, s)
	source := lastMessage(t, s).ID
	ask(t, s, c, Question{Source: SourcePermission, Options: []string{"Yes", AnswerNo}})
	if err := s.SendOffer(ctx, offer); err != nil {
		t.Fatal(err)
	}
	got := lastMessage(t, s)
	got.ID, got.CreatedAt = 0, 0
	want := Message{TaskID: id, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: "push it", SourceID: source, OfferID: offer, IdleOnly: true, State: MessageQueued}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("message = %+v, want %+v", got, want)
	}
	if err := s.SendOffer(ctx, offer); !errors.Is(err, ErrOfferClosed) {
		t.Errorf("second click: %v, want ErrOfferClosed", err)
	}
	if d := paste(t, s, c.RunID); d.Text != "push it" { // a permission request does not make it stale
		t.Errorf("paste = %+v", d)
	}
}

func TestOfferExpires(t *testing.T) {
	for name, event := range map[string]func(*testing.T, *Store, Caller){
		"new question": func(t *testing.T, s *Store, c Caller) { need(t, s, c) },
		"end of run":   func(t *testing.T, s *Store, c Caller) { endRunNow(t, s, c.RunID) },
		"result": func(t *testing.T, s *Store, _ Caller) {
			if err := s.SetTaskState(t.Context(), 1, TaskDone); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			offer := offered(t, s)
			event(t, s, c)
			wantOffer(t, s, offer, "expired")
			if err := s.SendOffer(t.Context(), offer); !errors.Is(err, ErrOfferClosed) {
				t.Errorf("click: %v, want ErrOfferClosed", err)
			}
		})
	}
}

// An offer made while a question is open is one more way to answer it. Only the first one counts.
func TestOfferForQuestion(t *testing.T) {
	recommended := 0
	setup := func(t *testing.T) (s *Store, c Caller, question, first, second int64) {
		s = newStore(t)
		c = activeRun(t, s, newTask(t, s))
		question = ask(t, s, c, Question{Source: SourceNeed, Text: "Push?", Options: []string{"No"}, Recommended: &recommended})
		return s, c, question, offered(t, s), offered(t, s)
	}
	for _, by := range []Author{AuthorUser, AuthorAutopilot} {
		t.Run("answer of "+string(by)+" first", func(t *testing.T) {
			s, _, id, first, second := setup(t)
			if err := s.Answer(t.Context(), id, by, "No"); err != nil {
				t.Fatal(err)
			}
			for _, offer := range []int64{first, second} {
				wantOffer(t, s, offer, "expired")
				if err := s.SendOffer(t.Context(), offer); !errors.Is(err, ErrOfferClosed) {
					t.Errorf("click on offer %d: %v, want ErrOfferClosed", offer, err)
				}
			}
			offerSent(t, s) // a later offer is no answer to this question
			if got := question(t, s, id); got.Answer != "No" || got.AnsweredBy != by {
				t.Errorf("question = %+v, want the first answer", got)
			}
		})
	}
	t.Run("offer first", func(t *testing.T) {
		s, c, id, first, second := setup(t)
		if err := s.SendOffer(t.Context(), first); err != nil {
			t.Fatal(err)
		}
		msg := lastMessage(t, s).ID
		wantQuestion(t, s, id, QuestionAnswered)
		if got := question(t, s, id); got.Answer != "push it" || got.AnsweredBy != AuthorUser {
			t.Errorf("question = %+v, want the offer's text from the user", got)
		}
		wantOffer(t, s, first, "sent")
		wantOffer(t, s, second, "expired")
		for _, by := range []Author{AuthorUser, AuthorAutopilot} {
			if err := s.Answer(t.Context(), id, by, "No"); !errors.Is(err, ErrQuestionClosed) {
				t.Errorf("answer of %s: %v, want ErrQuestionClosed", by, err)
			}
		}
		if d := paste(t, s, c.RunID); d.MessageID != msg {
			t.Errorf("claimed message %d, want %d", d.MessageID, msg)
		}
	})
	t.Run("without a question", func(t *testing.T) {
		s := newStore(t)
		activeRun(t, s, newTask(t, s))
		first, second := offered(t, s), offered(t, s)
		for _, offer := range []int64{first, second} {
			if err := s.SendOffer(t.Context(), offer); err != nil {
				t.Errorf("click on offer %d: %v", offer, err)
			}
		}
	})
}

// settle reads the log line of a prompt that StartTurn has stored.
func settle(t *testing.T, s *Store, c Caller, text string, byUser bool) {
	t.Helper()
	from := run(t, s, c.RunID).LogOffset
	log := LogRead{Path: "/log", From: from, Offset: from + 1, Prompts: []LogPrompt{{Text: text, Shown: text, ByUser: byUser}}}
	if err := s.RecordLog(t.Context(), c.RunID, log); err != nil {
		t.Fatal(err)
	}
}

// byAutopilot answers a new question of the run by autopilot, and returns the numbers of the question and the answer.
func byAutopilot(t *testing.T, s *Store, c Caller) (id, answer int64) {
	t.Helper()
	recommended := 0
	id = ask(t, s, c, Question{Source: SourceNeed, Options: []string{"Blue"}, Recommended: &recommended})
	if err := s.Answer(t.Context(), id, AuthorAutopilot, "Blue"); err != nil {
		t.Fatal(err)
	}
	return id, lastMessage(t, s).ID
}

func TestAutopilotAnswerIsWithdrawn(t *testing.T) {
	ctx := t.Context()
	setup := func(t *testing.T) (s *Store, c Caller, id, answer int64) {
		s = newStore(t)
		c = activeRun(t, s, newTask(t, s))
		id, answer = byAutopilot(t, s, c)
		return s, c, id, answer
	}
	for _, byUser := range []bool{true, false} {
		t.Run(fmt.Sprintf("prompt in the terminal, by the user: %v", byUser), func(t *testing.T) {
			s, c, id, answer := setup(t)
			startTurn(t, s, c, "take red")
			endTurn(t, s, c)
			if err := claimBy(t, s, c, WayWake); !errors.Is(err, ErrNoMessage) {
				t.Errorf("claim before the log: %v, want ErrNoMessage", err)
			}
			wantState(t, s, answer, MessageQueued)
			settle(t, s, c, "take red", byUser)
			if !byUser {
				if err := claimBy(t, s, c, WayWake); err != nil {
					t.Error(err)
				}
				return
			}
			if err := claimBy(t, s, c, WayWake); !errors.Is(err, ErrNoMessage) {
				t.Errorf("claim after the user's words: %v, want ErrNoMessage", err)
			}
			if m := message(t, s, answer); m.State != MessageUnsent || m.Reason != reasonWithdrawn {
				t.Errorf("answer = %+v, want it withdrawn", m)
			}
			wantQuestion(t, s, id, QuestionOpen)
		})
	}
	t.Run("prompt before the answer", func(t *testing.T) {
		s := newStore(t)
		c := activeRun(t, s, newTask(t, s))
		startTurn(t, s, c, "ask me")
		id, answer := byAutopilot(t, s, c)
		endTurn(t, s, c)
		settle(t, s, c, "ask me", true)
		wantState(t, s, answer, MessageQueued)
		wantQuestion(t, s, id, QuestionAnswered)
		if err := claimBy(t, s, c, WayWake); err != nil {
			t.Error(err)
		}
	})
	t.Run("the agent has asked again", func(t *testing.T) {
		s, c, id, answer := setup(t)
		next := need(t, s, c)
		queue(t, s, 1, "take red")
		paste(t, s, c.RunID)
		wantState(t, s, answer, MessageUnsent)
		wantQuestion(t, s, id, QuestionClosed)
		if q := question(t, s, next); q.State != QuestionOpen || !q.Held {
			t.Errorf("newer question = %+v, want it open and held", q)
		}
	})
	t.Run("text of an offer", func(t *testing.T) {
		s, c, id, answer := setup(t)
		msg := offerSent(t, s)
		if d := paste(t, s, c.RunID); d.MessageID != msg {
			t.Errorf("claimed message %d, want the user's %d", d.MessageID, msg)
		}
		wantState(t, s, answer, MessageUnsent)
		wantQuestion(t, s, id, QuestionOpen)
	})
	for _, clicked := range []bool{false, true} {
		t.Run(fmt.Sprintf("without proof, Resend clicked: %v", clicked), func(t *testing.T) {
			s, c, _, answer := setup(t)
			d, err := s.ClaimWake(ctx, c, withReceipt)
			if err != nil {
				t.Fatal(err)
			}
			markUncertain(t, s, d.ID)
			if clicked {
				resend(t, s, d)
			}
			startTurn(t, s, c, "take red")
			endTurn(t, s, c)
			if err := claimBy(t, s, c, WayWake); err == nil {
				t.Error("the answer was sent again after a prompt of an unknown author")
			}
			settle(t, s, c, "take red", true)
			if err := claimBy(t, s, c, WayWake); !errors.Is(err, ErrUnresolved) {
				t.Errorf("claim: %v, want ErrUnresolved", err)
			}
			if err := s.Resend(ctx, answer, d.ID); !errors.Is(err, ErrStale) {
				t.Errorf("Resend: %v, want ErrStale", err)
			}
			wantDiscard(t, s, c, d)
		})
	}
	for _, clicked := range []bool{false, true} { // before the user wrote
		for _, arrived := range []bool{false, true} {
			t.Run(fmt.Sprintf("without proof, then a text waits, Resend clicked: %v, arrived: %v", clicked, arrived), func(t *testing.T) {
				s, c, _, answer := setup(t)
				d, err := s.ClaimWake(ctx, c, withReceipt)
				if err != nil {
					t.Fatal(err)
				}
				markUncertain(t, s, d.ID)
				if clicked {
					resend(t, s, d)
				}
				red := queue(t, s, 1, "take red")
				if err := claimBy(t, s, c, WayWake); !errors.Is(err, ErrUnresolved) {
					t.Errorf("claim: %v, want ErrUnresolved", err)
				}
				if m := message(t, s, answer); m.State != MessageUncertain || m.Resend {
					t.Errorf("answer = %+v, want it uncertain without the mark", m)
				}
				if err := s.Resend(ctx, answer, d.ID); !errors.Is(err, ErrStale) {
					t.Errorf("Resend: %v, want ErrStale", err)
				}
				settle, want := s.Discard, MessageUnsent
				if arrived {
					settle, want = s.Arrived, MessageDelivered
				}
				if err := settle(ctx, answer, d.ID); err != nil {
					t.Fatal(err)
				}
				wantState(t, s, answer, want)
				if d := pasted(t, s, c.RunID); d.MessageID != red {
					t.Errorf("claimed message %d, want the user's %d", d.MessageID, red)
				}
			})
		}
	}
	t.Run("a question of the router stays", func(t *testing.T) {
		s := newStore(t)
		_, _, agent := asked(t, s)
		startTurn(t, s, agent, "wait for me")
		endTurn(t, s, agent)
		settle(t, s, agent, "wait for me", true)
		if err := claimBy(t, s, agent, WayWake); err != nil {
			t.Errorf("claim of the router's question: %v", err)
		}
	})
}

func TestAutopilotAgainstOffer(t *testing.T) {
	dir := t.TempDir()
	server, other := openBound(t, dir), open(t, dir)
	c := activeRun(t, server, newTask(t, server))
	recommended := 0
	for range 20 {
		id := ask(t, server, c, Question{Source: SourceNeed, Options: []string{"No"}, Recommended: &recommended})
		offer := offered(t, server)
		var autopilot, click error
		atOnce(func() { autopilot = server.Answer(t.Context(), id, AuthorAutopilot, "No") },
			func() { click = other.SendOffer(t.Context(), offer) })
		wantOneWinner(t, autopilot, click, ErrQuestionClosed, ErrOfferClosed)
	}
}

// An approval is for the work before the result, also when the same session continues the task.
func TestFinishedTaskStopsApprovals(t *testing.T) {
	kinds := map[string]func(*testing.T, *Store, Caller) int64{
		"answer": func(t *testing.T, s *Store, c Caller) int64 { return answered(t, s, c, "yes") },
		"offer":  func(t *testing.T, s *Store, _ Caller) int64 { return offerSent(t, s) },
	}
	for name, send := range kinds {
		for _, end := range []TaskState{TaskDone, TaskMoved} {
			setup := func(t *testing.T) (s *Store, c Caller, msg int64, reopen func()) {
				s = newStore(t)
				c = activeRun(t, s, newTask(t, s))
				return s, c, send(t, s, c), func() {
					t.Helper()
					for _, to := range []TaskState{end, TaskNew} {
						if err := s.SetTaskState(t.Context(), 1, to); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			name := name + ", " + string(end)
			t.Run(name+" before the claim", func(t *testing.T) {
				s, c, msg, reopen := setup(t)
				reopen()
				if got := message(t, s, msg); got.State != MessageUnsent || got.Reason != reasonFinished {
					t.Errorf("message = %+v, want unsent with the reason", got)
				}
				next := queue(t, s, 1, "next")
				if d := paste(t, s, c.RunID); d.MessageID != next {
					t.Errorf("claimed message %d, want %d", d.MessageID, next)
				}
			})
			t.Run(name+" before Return", func(t *testing.T) {
				s, c, msg, reopen := setup(t)
				d := paste(t, s, c.RunID)
				advance(t, s, d.ID, PhasePasted)
				reopen()
				if err := s.AdvancePaste(t.Context(), d.ID, PhaseReturnPending); !errors.Is(err, ErrStale) {
					t.Errorf("Return: %v, want ErrStale", err)
				}
				wantState(t, s, msg, MessageUncertain)
				if err := s.Resend(t.Context(), msg, d.ID); !errors.Is(err, ErrStale) {
					t.Errorf("Resend: %v, want ErrStale", err)
				}
			})
			t.Run(name+" between Resend and the claim", func(t *testing.T) {
				s, c, msg, reopen := setup(t)
				d := paste(t, s, c.RunID)
				markUncertain(t, s, d.ID)
				resend(t, s, d)
				reopen()
				if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrUnresolved) {
					t.Errorf("claim: %v, want ErrUnresolved", err)
				}
				if got := message(t, s, msg); got.State != MessageUncertain || got.Resend {
					t.Errorf("message = %+v, want uncertain without the mark", got)
				}
			})
		}
	}
}

// An answer and a text from an offer count only for the question and the run that the user saw.
func TestStaleTexts(t *testing.T) {
	kinds := map[string]func(*testing.T, *Store, Caller) int64{
		"answer": func(t *testing.T, s *Store, c Caller) int64 { return answered(t, s, c, "yes") },
		"offer":  func(t *testing.T, s *Store, _ Caller) int64 { return offerSent(t, s) },
		"offer beside a question": func(t *testing.T, s *Store, c Caller) int64 {
			need(t, s, c)
			return offerSent(t, s)
		},
	}
	for name, send := range kinds {
		setup := func(t *testing.T) (*Store, Caller, int64) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			return s, c, send(t, s, c)
		}
		t.Run(name+" is sent", func(t *testing.T) {
			s, c, msg := setup(t)
			if d := pasted(t, s, c.RunID); d.MessageID != msg {
				t.Errorf("claimed message %d, want %d", d.MessageID, msg)
			}
		})
		t.Run(name+" before the claim", func(t *testing.T) {
			s, c, msg := setup(t)
			need(t, s, c)
			if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrNoMessage) {
				t.Errorf("claim: %v, want ErrNoMessage", err)
			}
			if got := message(t, s, msg); got.State != MessageUnsent || got.Reason != reasonNewQuestion {
				t.Errorf("message = %+v, want unsent with the reason", got)
			}
			next := queue(t, s, 1, "next")
			if d := paste(t, s, c.RunID); d.MessageID != next {
				t.Errorf("claimed message %d, want %d", d.MessageID, next)
			}
		})
		t.Run(name+" before Return", func(t *testing.T) {
			s, c, msg := setup(t)
			d := paste(t, s, c.RunID)
			advance(t, s, d.ID, PhasePasted)
			need(t, s, c)
			if err := s.AdvancePaste(t.Context(), d.ID, PhaseReturnPending); !errors.Is(err, ErrStale) {
				t.Errorf("Return: %v, want ErrStale", err)
			}
			wantState(t, s, msg, MessageUncertain)
			if got := delivery(t, s, d.ID); got.State != DeliveryUncertain || got.Phase != PhasePasted {
				t.Errorf("delivery = %+v, want uncertain in phase pasted", got)
			}
			if err := s.Resend(t.Context(), msg, d.ID); !errors.Is(err, ErrStale) {
				t.Errorf("Resend: %v, want ErrStale", err)
			}
			wantDiscard(t, s, c, d)
		})
		t.Run(name+" after the task was closed", func(t *testing.T) {
			for _, to := range []TaskState{TaskDone, TaskMoved} {
				s, c, _ := setup(t)
				d := paste(t, s, c.RunID)
				markUncertain(t, s, d.ID)
				if err := s.SetTaskState(t.Context(), 1, to); err != nil {
					t.Fatal(err)
				}
				wantDiscard(t, s, c, d)
			}
		})
		t.Run(name+" between Resend and the claim", func(t *testing.T) {
			s, c, msg := setup(t)
			d := paste(t, s, c.RunID)
			markUncertain(t, s, d.ID)
			resend(t, s, d)
			need(t, s, c)
			if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrUnresolved) {
				t.Errorf("claim: %v, want ErrUnresolved", err)
			}
			if got := message(t, s, msg); got.State != MessageUncertain || got.Resend {
				t.Errorf("message = %+v, want uncertain without the mark", got)
			}
		})
		t.Run(name+" after the run", func(t *testing.T) {
			s, c, msg := setup(t)
			sent := paste(t, s, c.RunID)
			endRunNow(t, s, c.RunID)
			if err := s.Resend(t.Context(), msg, sent.ID); !errors.Is(err, ErrStale) {
				t.Errorf("Resend: %v, want ErrStale", err)
			}
			if err := s.Discard(t.Context(), msg, sent.ID); err != nil {
				t.Errorf("Discard: %v", err)
			}
			wantState(t, s, msg, MessageUnsent)
		})
	}
}

// wantDiscard discards an uncertain text that may no longer be sent, and checks that the next one can go.
func wantDiscard(t *testing.T, s *Store, c Caller, d Delivery) {
	t.Helper()
	next := queue(t, s, 1, "next")
	if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrUnresolved) {
		t.Errorf("claim before Discard: %v, want ErrUnresolved", err)
	}
	if err := s.Discard(t.Context(), d.MessageID, d.ID+1); !errors.Is(err, ErrNotUncertain) {
		t.Errorf("Discard of another delivery: %v, want ErrNotUncertain", err)
	}
	if err := s.Discard(t.Context(), d.MessageID, d.ID); err != nil {
		t.Fatal(err)
	}
	wantState(t, s, d.MessageID, MessageUnsent)
	if got := delivery(t, s, d.ID).State; got != DeliveryClosed {
		t.Errorf("delivery = %s, want closed", got)
	}
	if err := s.Discard(t.Context(), d.MessageID, d.ID); !errors.Is(err, ErrNotUncertain) {
		t.Errorf("Discard again: %v, want ErrNotUncertain", err)
	}
	if got := pasted(t, s, c.RunID); got.MessageID != next {
		t.Errorf("claimed message %d, want %d", got.MessageID, next)
	}
	startTurn(t, s, c, "next")
	wantState(t, s, next, MessageDelivered)
}

// discarded says what the page is told about a message of task 1.
func discarded(t *testing.T, s *Store, id int64) bool {
	t.Helper()
	_, list, _, _, err := s.Conversation(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		if e.ID == id {
			return e.Discarded()
		}
	}
	t.Fatalf("message %d is not in the conversation", id)
	return false
}

func TestUnknownPromptIsChecked(t *testing.T) {
	for _, taskID := range []int64{1, 0} {
		s := newStore(t)
		newTask(t, s)
		c := activeRun(t, s, taskID)
		startTurn(t, s, c, "typed")
		got := lastMessage(t, s)
		got.CreatedAt = 0
		want := Message{ID: 1, TaskID: taskID, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: "typed", RunID: c.RunID, PromptID: "p1", State: MessageChecking}
		if taskID == 0 {
			want.Recipient = ToRouter
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("message = %+v, want %+v", got, want)
		}
	}
}

// What the user answered to the agent's last words must not reach a later moment of its work.
func TestSilenceAnswerAndNextTurn(t *testing.T) {
	kinds := map[string]func(*testing.T, *Store, int64) int64{
		"answer": func(t *testing.T, s *Store, question int64) int64 {
			if err := s.Answer(t.Context(), question, AuthorUser, "push it"); err != nil {
				t.Fatal(err)
			}
			return lastMessage(t, s).ID
		},
		"offer": func(t *testing.T, s *Store, _ int64) int64 { return offerSent(t, s) },
	}
	for name, send := range kinds {
		setup := func(t *testing.T) (*Store, Caller, int64) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			startTurn(t, s, c, "typed")
			endTurn(t, s, c)
			return s, c, send(t, s, ask(t, s, c, Question{Source: SourceSilence, Text: "Push it?"}))
		}
		t.Run(name+" starts the turn", func(t *testing.T) {
			s, c, msg := setup(t)
			d := pasted(t, s, c.RunID)
			startTurn(t, s, c, "push it")
			wantState(t, s, msg, MessageDelivered)
			if got := delivery(t, s, d.ID).State; got != DeliveryDelivered || message(t, s, msg).Expired {
				t.Errorf("delivery = %s, want delivered", got)
			}
		})
		t.Run(name+" waits", func(t *testing.T) {
			s, c, msg := setup(t)
			startTurn(t, s, c, "draft")
			if got := message(t, s, msg); got.State != MessageUnsent || got.Reason != reasonNewTurn {
				t.Errorf("message = %+v, want unsent with the reason", got)
			}
			if discarded(t, s, msg) {
				t.Error("a text that was never sent counts as discarded")
			}
		})
		t.Run(name+" is behind Return", func(t *testing.T) {
			s, c, msg := setup(t)
			d := pasted(t, s, c.RunID)
			startTurn(t, s, c, "draft")
			markUncertain(t, s, d.ID)
			if err := s.Resend(t.Context(), msg, d.ID); !errors.Is(err, ErrStale) {
				t.Errorf("Resend: %v, want ErrStale", err)
			}
			startTurn(t, s, c, "push it") // it was in Claude's queue
			wantState(t, s, msg, MessageDelivered)
			if err := s.Discard(t.Context(), msg, d.ID); !errors.Is(err, ErrNotUncertain) {
				t.Errorf("Discard after the proof: %v, want ErrNotUncertain", err)
			}
		})
		t.Run(name+" is discarded", func(t *testing.T) {
			s, c, msg := setup(t)
			d := paste(t, s, c.RunID)
			markUncertain(t, s, d.ID)
			startTurn(t, s, c, "draft")
			endTurn(t, s, c)
			wantDiscard(t, s, c, d)
			if got := message(t, s, msg).Reason; got != reasonDiscarded {
				t.Errorf("reason = %q, want %q", got, reasonDiscarded)
			}
			if !discarded(t, s, msg) {
				t.Error("the page is not told that the text may have been read")
			}
		})
		t.Run(name+" waits after Resend", func(t *testing.T) {
			s, c, msg := setup(t)
			d := paste(t, s, c.RunID)
			markUncertain(t, s, d.ID)
			resend(t, s, d)
			startTurn(t, s, c, "draft")
			endTurn(t, s, c)
			if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrUnresolved) {
				t.Errorf("claim: %v, want ErrUnresolved", err)
			}
			if got := message(t, s, msg); got.State != MessageUncertain || got.Resend {
				t.Errorf("message = %+v, want uncertain without the mark", got)
			}
		})
	}
	t.Run("other texts stay", func(t *testing.T) {
		s := newStore(t)
		c := activeRun(t, s, newTask(t, s))
		startTurn(t, s, c, "typed")
		endTurn(t, s, c)
		ask(t, s, c, Question{Source: SourceSilence, Text: "Push it?"})
		text := queue(t, s, 1, "text")
		startTurn(t, s, c, "draft")
		later := offerSent(t, s) // made for this turn, not for the last words before it
		answer := answered(t, s, c, "yes")
		endTurn(t, s, c)
		startTurn(t, s, c, "draft")
		for _, id := range []int64{text, later, answer} {
			wantState(t, s, id, MessageQueued)
		}
	})
}
