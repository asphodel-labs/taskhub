package report

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// reviewer is agtermctl. It opens the review R, or gives a refusal.
type reviewer struct {
	refusal string
	failure string // what agtermctl itself says when it cannot open the review
	old     bool   // it does not know reviews
	review  string // what "review show" gives, or a refusal
	calls   []string
	dir     string
	cards   string
	opened  func()
}

func (r *reviewer) Run(ctx context.Context, _, name string, args ...string) (string, string, int, error) {
	r.calls = append(r.calls, name+" "+strings.Join(args[:3], " "))
	switch {
	case r.old:
		return "", "Error: Unexpected argument 'open'", 64, nil
	case args[1] == "show" && !strings.HasPrefix(r.review, "{"):
		return `{"ok":false,"error":"` + r.review + `"}`, "", 1, nil
	case args[1] == "show":
		return `{"ok":true,"result":{"review":` + r.review + `}}`, "", 0, nil
	case args[1] != "open":
		return `{"ok":true,"result":{}}`, "", 0, nil
	case r.refusal != "":
		return `{"ok":false,"error":"` + r.refusal + `"}`, "", 1, nil
	}
	if r.failure != "" {
		return "", r.failure, 1, nil
	}
	r.dir = execx.Dir(ctx)
	if r.opened != nil {
		r.opened()
	}
	if i := slices.Index(args, "--cards"); i >= 0 {
		cards, err := os.ReadFile(args[i+1])
		if err != nil {
			return "", "", -1, err
		}
		r.cards = string(cards)
	}
	return `{"ok":true,"result":{"id":"R` + string(rune('0'+len(r.calls))) + `"}}`, "", 0, nil
}

func TestReviewCode(t *testing.T) {
	s, r := newSession(t, false), &reviewer{}
	s.env.Git = r
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out := s.ok("review-code", "Right?", "--diff", "main HEAD", "--dir", dir, "--at", "a b.go:old:3: Why?\n- One\n- Two (Recommended)", "--at", "c.go: And: this?")
	if !strings.Contains(out, "End your turn now") || r.dir != dir || r.calls[0] != "agtermctl review open --diff" {
		t.Errorf("output = %q, in %q: calls = %q", out, r.dir, r.calls)
	}
	const cards = `[{"kind":"question","path":"a b.go","side":"old","lines":"3","text":"Why?","options":[{"label":"One","recommended":false},{"label":"Two","recommended":true}]},` +
		`{"kind":"question","path":"c.go","lines":null,"text":"And: this?"}]`
	if r.cards != cards {
		t.Errorf("cards = %s\nwant %s", r.cards, cards)
	}
	q, err := s.store.Question(t.Context(), 1)
	if err != nil || q.Text != "Right?" || q.CodeName != "main HEAD in "+filepath.Base(dir) || q.Asked != 2 || q.Recommended != nil {
		t.Errorf("question = %+v, %v", q, err)
	}

	// a second one replaces it, here of a folder
	r.calls, r.review = nil, `{"state":"open"}`
	s.ok("review-code", "And this?", "--folder", dir, "--at", "c.go:2: Why?")
	if want := []string{"agtermctl review show R1", "agtermctl review cancel R1", "agtermctl review open --folder"}; !slices.Equal(r.calls, want) {
		t.Errorf("calls = %q, want %q", r.calls, want)
	}
	if strings.Contains(r.cards, "side") {
		t.Errorf("cards = %s, want no side in a folder", r.cards)
	}
	for id, want := range map[int64]store.QuestionState{1: store.QuestionClosed, 2: store.QuestionOpen} {
		if q, err := s.store.Question(t.Context(), id); err != nil || q.State != want {
			t.Errorf("question %d = %+v, %v, want %s", id, q, err, want)
		}
	}
}

// The user has written into the older review since the hub read it last, or the hub does not run.
func TestReviewCodeKeepsNotes(t *testing.T) {
	const (
		show, cancel = "agtermctl review show R1", "agtermctl review cancel R1"
		again        = "agtermctl review open --diff"
	)
	for name, tt := range map[string]struct {
		review string
		want   string // the text of the saved note
		calls  []string
	}{
		"open":      {`{"state":"open","draft":{"notes":[{"anchor":{"path":"a.go"},"text":"Why?"}]}}`, "Why?", []string{show, cancel, again}},
		"submitted": {`{"state":"submitted","answer":{"by":"user","notes":[{"path":"a.go","text":"Why?"}]}}`, "Why?", []string{show, again}},
		"cancelled": {`{"state":"cancelled","answer":{"by":"user"}}`, "Draft", []string{show, again}},
		"forgotten": {"review.show: no such review: R1", "Draft", []string{show, again}},
		"no answer": {"busy", "Draft", []string{show}},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := newSession(t, false), &reviewer{}
			s.env.Git = r
			s.ok("review-code", "Right?", "--diff", "a")
			old, err := s.store.CodeReview(t.Context(), 1)
			if err = errors.Join(err, s.store.SaveCodeNotes(t.Context(), old, []store.CodeNote{{Path: "a.go", Text: "Draft"}}, nil)); err != nil {
				t.Fatal(err)
			}
			r.calls, r.review = nil, tt.review
			if name == "no answer" {
				s.refused("busy. "+closedToo, "review-code", "And this?", "--diff", "a")
			} else {
				s.ok("review-code", "And this?", "--diff", "a")
			}
			if !slices.Equal(r.calls, tt.calls) {
				t.Errorf("calls = %q, want %q", r.calls, tt.calls)
			}
			// the engine then ends it, and closes it in agterm if it is still open
			left, err := s.store.CodeReviews(t.Context())
			if err != nil || len(left) == 0 || left[0].QuestionID != 1 || left[0].State != store.QuestionClosed || len(left[0].Notes) != 1 || left[0].Notes[0].Text != tt.want {
				t.Errorf("reviews = %+v, %v, want the first one for the engine with the note %q", left, err, tt.want)
			}
		})
	}
}

const closedToo = "Your earlier question and its review are closed, so ask again"

// The older review goes first, so the agent must learn that it is gone also if the new one does not open.
func TestReviewCodeRefusesAfterAnother(t *testing.T) {
	for name, tt := range map[string]struct {
		reviewer
		want string
	}{
		"refusal":     {reviewer{refusal: "review.open: no changes to review"}, "nothing was asked: no changes to review. "},
		"taken place": {reviewer{refusal: "overlay already open"}, "review` instead. "},
		"git failed":  {reviewer{failure: "Error: git diff failed: bad revision"}, "bad revision. "},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := newSession(t, false), &reviewer{}
			s.env.Git = r
			s.ok("review-code", "Right?", "--diff", "a")
			r.review, r.refusal, r.failure = `{"state":"open"}`, tt.refusal, tt.failure
			s.refused(tt.want+closedToo, "review-code", "And this?", "--diff", "b")
			if q, err := s.store.Question(t.Context(), 1); err != nil || q.State != store.QuestionClosed {
				t.Errorf("question = %+v, %v, want it closed", q, err)
			}
			// the next refusal closes nothing
			if _, err := s.run("review-code", "And this?", "--diff", "b"); err == nil || strings.Contains(err.Error(), closedToo) {
				t.Errorf("again: %v", err)
			}
		})
	}
}

func TestReviewCodeRefuses(t *testing.T) {
	s, r := newSession(t, false), &reviewer{}
	s.env.Git = r
	for _, tt := range []struct {
		want string
		args []string
	}{
		{"either --diff", nil},
		{"either --diff", []string{"--diff", "a", "--folder", "."}},
		{"one or two revisions", []string{"--diff", "a b c"}},
		{"not a revision", []string{"--diff", "--staged"}},
		{"only with --diff", []string{"--folder", ".", "--dir", "."}},
		{"does not start with a place", []string{"--diff", "a", "--at", "Why?"}},
		{"no valid lines", []string{"--diff", "a", "--at", "a.go:5-3: Why?"}},
		{"has no question", []string{"--diff", "a", "--at", "a.go:5: "}},
		{"no lines before a change", []string{"--folder", ".", "--at", "a.go:old:5: Why?"}},
	} {
		s.refused(tt.want, append([]string{"review-code", "Right?"}, tt.args...)...)
	}
	if len(r.calls) != 0 {
		t.Errorf("calls = %q, want none", r.calls)
	}
	for refusal, want := range map[string]string{
		"overlay already open":                          "is open over your session",
		"review.open: no changes to review":             "nothing was asked: no changes to review",
		"review.open: lines 9 are not on the new side ": "nothing was asked: lines 9",
	} {
		r.refusal = refusal
		s.refused(want, "review-code", "Right?", "--diff", "a")
	}
	r.old = true
	s.refused("ends in .diff", "review-code", "Right?", "--diff", "a")
	if _, err := s.store.Question(t.Context(), 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a refused review left a question: %v", err)
	}
}

// The question cannot be saved, so the review must not stay open.
func TestReviewCodeNotSaved(t *testing.T) {
	s, r := newSession(t, false), &reviewer{}
	s.env.Git = r
	r.opened = func() { // the session ends while git runs
		db, err := sql.Open("sqlite", filepath.Join(s.env.DataDir, "hub.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(t.Context(), `UPDATE runs SET state = 'ended'`); errors.Join(err, db.Close()) != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.run("review-code", "Right?", "--diff", "a"); err == nil {
		t.Error("a question of an ended session was saved")
	}
	if want := []string{"agtermctl review open --diff", "agtermctl review cancel R1"}; !slices.Equal(r.calls, want) {
		t.Errorf("calls = %q, want the review closed again", r.calls)
	}
}
