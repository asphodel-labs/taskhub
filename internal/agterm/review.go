package agterm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/execx"
)

var (
	// ErrNoReviews means that this agterm, or its agtermctl, is older than its reviews.
	ErrNoReviews = errors.New("this agterm has no such reviews; update it to 0.51.0 or later")
	// ErrNoReview means that agterm does not know a review, or not any more: it keeps the last 32 answers.
	ErrNoReview = errors.New("no such review")
)

// usageCode is the exit code of agtermctl for a command or an option that it does not know.
const usageCode = 64

// The states of a review.
const (
	ReviewOpen      = "open"
	ReviewSubmitted = "submitted"
	ReviewCancelled = "cancelled"
)

// ByUser says that a review was ended on a screen, and not by a command or with its session.
const ByUser = "user"

// Review is a review of agterm with what the user has written so far, or with the answer once it has ended. A cancel leaves
// no notes and replies.
type Review struct {
	ID      string
	State   string
	By      string // who ended it, see ByUser
	Notes   []ReviewNote
	Replies []ReviewReply // only to cards that have one
}

// ReviewPlace is where a note or a card is. Side is old or new, and empty for a whole file and in a folder. First is 0 for a
// whole file.
type ReviewPlace struct {
	Path        string
	Side        string
	First, Last int
}

// ReviewNote is a note of the user.
type ReviewNote struct {
	ReviewPlace
	Text string
}

// ReviewReply is what the user answered to a card.
type ReviewReply struct {
	Card     string // A1 for the first card
	Picks    []string
	Text     string
	Deferred bool // open: the user says why in a note on the file
}

// lines writes the lines as agterm does, such as 4 or 4-6.
func (p ReviewPlace) lines() string {
	if p.Last > p.First {
		return fmt.Sprintf("%d-%d", p.First, p.Last)
	}
	return strconv.Itoa(p.First)
}

// UnmarshalJSON reads both forms of agterm: that of an open review and that of an ended one.
func (r *Review) UnmarshalJSON(data []byte) error {
	type reply struct {
		ID       string   `json:"id"`
		Picks    []string `json:"picks"`
		Text     string   `json:"text"`
		Deferred bool     `json:"deferred"`
	}
	var in struct {
		ID    string `json:"id"`
		State string `json:"state"`
		Cards []struct {
			ID string `json:"id"`
		} `json:"cards"`
		Draft struct {
			Notes []struct {
				Anchor struct {
					Path  string `json:"path"`
					Side  string `json:"side"`
					Lines struct {
						First int `json:"first"`
						Last  int `json:"last"`
					} `json:"lines"`
				} `json:"anchor"`
				Text string `json:"text"`
			} `json:"notes"`
			Replies map[string]reply `json:"replies"`
		} `json:"draft"`
		Answer struct {
			By    string `json:"by"`
			Notes []struct {
				Path  string `json:"path"`
				Side  string `json:"side"`
				Lines string `json:"lines"`
				Text  string `json:"text"`
			} `json:"notes"`
			Replies []reply `json:"replies"`
		} `json:"answer"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	*r = Review{ID: in.ID, State: in.State, By: in.Answer.By}
	for _, n := range in.Draft.Notes {
		a := n.Anchor
		r.Notes = append(r.Notes, ReviewNote{ReviewPlace{a.Path, a.Side, a.Lines.First, a.Lines.Last}, n.Text})
	}
	for _, n := range in.Answer.Notes {
		place := ReviewPlace{Path: n.Path, Side: n.Side}
		if n.Lines != "" {
			first, last, several := strings.Cut(n.Lines, "-")
			if !several {
				last = first
			}
			var err1, err2 error
			place.First, err1 = strconv.Atoi(first)
			place.Last, err2 = strconv.Atoi(last)
			if err := errors.Join(err1, err2); err != nil {
				return fmt.Errorf("the lines %q of a note: %w", n.Lines, err)
			}
		}
		r.Notes = append(r.Notes, ReviewNote{place, n.Text})
	}
	add := func(id string, a reply) {
		r.Replies = append(r.Replies, ReviewReply{Card: id, Picks: a.Picks, Text: a.Text, Deferred: a.Deferred})
	}
	for _, card := range in.Cards {
		if a, ok := in.Draft.Replies[card.ID]; ok {
			add(card.ID, a)
		}
	}
	for _, a := range in.Answer.Replies {
		add(a.ID, a)
	}
	return nil
}

// OpenDiff opens a review of the changes between two commits of a repository over a session, and returns its id.
func (w *Window) OpenDiff(ctx context.Context, session, repository, base, head, title string) (string, error) {
	res, err := w.onSession(execx.WithDir(ctx, repository), "", session, "review", "open", "--diff", base, head, "--title="+title, "--tag", "taskhub")
	return newID(res, reviewError(err))
}

// ReviewCard is a question at a place of a review.
type ReviewCard struct {
	ReviewPlace
	Text        string
	Options     []string
	Recommended *int // position in Options, nil if none is recommended
}

// OpenCode opens a review with questions over a session, and returns its id. what is what it shows, as arguments of
// agtermctl, and git runs in dir.
func (w *Window) OpenCode(ctx context.Context, session, dir string, what []string, title string, cards []ReviewCard) (id string, err error) {
	args := append(append([]string{"review", "open"}, what...), "--title="+title, "--tag", "taskhub")
	if len(cards) > 0 {
		file, err := writeCards(cards)
		if err != nil {
			return "", err
		}
		defer func() { err = errors.Join(err, os.Remove(file)) }() // agterm has read it
		args = append(args, "--cards", file)
	}
	res, err := w.onSession(execx.WithDir(ctx, dir), "", session, args...)
	return newID(res, reviewError(err))
}

func writeCards(cards []ReviewCard) (path string, err error) {
	type option struct {
		Label       string `json:"label"`
		Recommended bool   `json:"recommended"`
	}
	type card struct {
		Kind    string   `json:"kind"`
		Path    string   `json:"path"`
		Side    string   `json:"side,omitempty"`
		Lines   *string  `json:"lines"`
		Text    string   `json:"text"`
		Options []option `json:"options,omitempty"`
	}
	var out []card
	for _, c := range cards {
		one := card{Kind: "question", Path: c.Path, Text: c.Text}
		if c.First > 0 {
			lines := c.lines()
			one.Side, one.Lines = c.Side, &lines
		}
		for i, label := range c.Options {
			one.Options = append(one.Options, option{label, c.Recommended != nil && *c.Recommended == i})
		}
		out = append(out, one)
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("encode the questions of a review: %w", err)
	}
	file, err := os.CreateTemp("", "taskhub-cards-*.json")
	if err != nil {
		return "", fmt.Errorf("write the questions of a review: %w", err)
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return "", errors.Join(fmt.Errorf("write the questions of a review: %w", err), os.Remove(file.Name()))
	}
	return file.Name(), nil
}

// MoveReview shows an open review over another session of its window. The command takes no --window.
func (w *Window) MoveReview(ctx context.Context, id, session string) error {
	_, err := run(ctx, w.runner, "", "review", "move", id, "--target", session)
	return reviewError(err)
}

// Review reads a review, open or not.
func (w *Window) Review(ctx context.Context, id string) (Review, error) {
	res, err := run(ctx, w.runner, "", "review", "show", id)
	if err != nil {
		return Review{}, reviewError(err)
	}
	if res.Review == nil {
		return Review{}, errors.New("agtermctl review show: the reply has no review")
	}
	return *res.Review, nil
}

// WriteReviewNote writes a note into an open review, in place of the one that is there.
func (w *Window) WriteReviewNote(ctx context.Context, id string, note ReviewNote) error {
	args := []string{"review", "note", id, "--path", note.Path}
	if note.First == 0 {
		args = append(args, "--file")
	} else {
		args = append(args, "--lines", note.lines(), "--side", note.Side)
	}
	_, err := run(ctx, w.runner, "", append(args, "--", note.Text)...)
	return reviewError(err)
}

// CancelReview ends an open review without an answer. Its notes are gone.
func (w *Window) CancelReview(ctx context.Context, id string) error {
	_, err := run(ctx, w.runner, "", "review", "cancel", id)
	return reviewError(err)
}

// reviewError finds out what a failure of a review command means.
func reviewError(err error) error {
	var exit exitError
	switch {
	case errors.As(err, &exit) && int(exit) == usageCode, errors.Is(err, ErrRefused) && strings.HasPrefix(Refusal(err), "unknown command"):
		return errors.Join(ErrNoReviews, err)
	case errors.Is(err, ErrRefused) && strings.Contains(err.Error(), ": "+ErrNoReview.Error()):
		return errors.Join(ErrNoReview, err)
	}
	return overlayError(err)
}

// Refusal returns the reason that agterm gave, or "".
func Refusal(err error) string {
	if !errors.Is(err, ErrRefused) {
		return ""
	}
	_, reason, _ := strings.Cut(err.Error(), ErrRefused.Error()+": ")
	return reason
}
