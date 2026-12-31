package report

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const reviewTimeout = 30 * time.Second // agterm runs git before it opens a review

// reviewCode asks the user to review a diff or a folder in agterm. The review opens over the session of the agent, and the
// user can show it over the page of the hub.
func (c Call) reviewCode(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, 1); err != nil {
		return "", err
	}
	run, err := c.Store.CheckCaller(ctx, c.Caller)
	if err != nil {
		return "", err
	}
	if run.TaskID == 0 {
		return "", store.ErrNotTask
	}
	dir, what, name, err := c.codeToReview()
	if err != nil {
		return "", err
	}
	q := store.Question{Source: store.SourceNeed, Text: c.Args.Texts[0], Code: &store.CodeReview{Name: name}}
	var cards []agterm.ReviewCard
	for _, value := range c.Args.Flags["at"] {
		card, err := codeCard(value, what[0] == "--folder")
		if err != nil {
			return "", err
		}
		cards = append(cards, card)
		q.Code.Asked = append(q.Code.Asked, store.CodeNote{Path: card.Path, Old: card.Side == "old", From: card.First, To: card.Last, Text: card.Text})
	}
	_, id, err := c.Store.Binding(ctx)
	if err != nil {
		return "", err
	}
	window := agterm.NewWindow(c.Git, id)
	ctx, cancel := context.WithTimeout(ctx, reviewTimeout)
	defer cancel()
	closed, err := c.closeReviews(ctx, window)
	if err == nil {
		q.Code.ID, err = window.OpenCode(ctx, run.SessionID, dir, what, name, cards)
		err = c.notOpened(err)
	}
	if err != nil && closed {
		err = fmt.Errorf("%w. Your earlier question and its review are closed, so ask again", err)
	}
	if err != nil {
		return "", err
	}
	if _, err := c.Store.OpenQuestion(ctx, c.Caller, q); err != nil {
		return "", errors.Join(err, window.CancelReview(context.WithoutCancel(ctx), q.Code.ID))
	}
	return "The user sees the question, and the review in agterm. " + endTurn, nil
}

// closeReviews makes room for a new review: the older question is replaced, as with need. It saves the notes of the user
// first, because a cancelled review gives none back. The hub adds them to the conversation. After an error it also closes the review.
// closed says whether an open question was closed, also after an error.
func (c Call) closeReviews(ctx context.Context, window *agterm.Window) (closed bool, err error) {
	open, err := c.Store.CodeReviewsOf(ctx, c.Caller)
	if err != nil {
		return closed, err
	}
	for _, r := range open {
		// first the question, so that the hub does not take the cancel for the end of a review that still counts
		if err := c.Store.CloseQuestion(ctx, r.QuestionID); err != nil {
			return closed, err
		}
		closed = closed || r.State == store.QuestionOpen
		now, err := window.Review(ctx, r.ID)
		if errors.Is(err, agterm.ErrNoReview) || err == nil && now.State == agterm.ReviewCancelled {
			continue
		}
		if err != nil {
			return closed, err
		}
		notes, replies := store.WrittenIn(now)
		if err := c.Store.SaveCodeNotes(ctx, r, notes, replies); err != nil {
			return closed, err
		}
		if now.State == agterm.ReviewSubmitted {
			continue
		}
		if err := window.CancelReview(ctx, r.ID); err != nil && !errors.Is(err, agterm.ErrRefused) { // a refusal: it is over
			return closed, err
		}
	}
	return closed, nil
}

func (c Call) notOpened(err error) error {
	const instead = "Nothing was asked. Save the diff to a file that ends in .diff and use `%s review` instead"
	switch {
	case errors.Is(err, agterm.ErrNoReviews):
		return fmt.Errorf("this agterm has no such reviews. "+instead, c.Command)
	case errors.Is(err, agterm.ErrOverlayOpen):
		return fmt.Errorf("a page, a program or another review is open over your session. Close it if it is yours. "+instead, c.Command)
	}
	if reason := agterm.Refusal(err); reason != "" {
		return fmt.Errorf("agterm did not open the review, and nothing was asked: %s", strings.TrimPrefix(reason, "review.open: "))
	}
	return err
}

// codeToReview returns the folder in which git runs, what agtermctl must show, and its name for the user.
func (c Call) codeToReview() (dir string, what []string, name string, err error) {
	last := func(flag string) string {
		values := c.Args.Flags[flag]
		if len(values) == 0 {
			return ""
		}
		return values[len(values)-1]
	}
	diff, folder := strings.Fields(last("diff")), last("folder")
	if (len(diff) == 0) == (folder == "") {
		return "", nil, "", BadUsage("give either --diff, such as --diff 'main...HEAD', or --folder")
	}
	if len(diff) > 2 {
		return "", nil, "", BadUsage("--diff takes one or two revisions")
	}
	for _, revision := range diff {
		if strings.HasPrefix(revision, "-") {
			return "", nil, "", BadUsage("%q is not a revision", revision)
		}
	}
	at := last("dir")
	if folder != "" {
		if at != "" {
			return "", nil, "", BadUsage("--dir goes only with --diff")
		}
		at = folder
	}
	if at == "" {
		at = "."
	}
	if dir, err = resolve(at); err != nil {
		return "", nil, "", err
	}
	if foreign, err := inOtherHub(c.DataDir, dir); err != nil {
		return "", nil, "", err
	} else if foreign {
		return "", nil, "", errors.New("this folder belongs to another hub")
	}
	if folder != "" {
		return dir, []string{"--folder", dir}, filepath.Base(dir), nil
	}
	name = strings.Join(diff, " ")
	if last("dir") != "" {
		name += " in " + filepath.Base(dir)
	}
	return dir, append([]string{"--diff"}, diff...), name, nil
}

// atCode matches the value of --at: the path, then old for a line before the change, then the lines, and the question.
var atCode = regexp.MustCompile(`(?s)^\s*(\S.*?)(?::(?:(old|new):)?(\d+)(?:-(\d+))?)?:\s+(.*)$`)

// codeCard reads a value of --at. In a folder there is only one side.
func codeCard(value string, inFolder bool) (agterm.ReviewCard, error) {
	m := atCode.FindStringSubmatch(value)
	if m == nil {
		return agterm.ReviewCard{}, BadUsage("--at %q does not start with a place, such as 'src/a.go:12-15: question', 'src/a.go:old:12: question' for a line before the change, "+
			"or 'src/a.go: question' for a whole file", firstLine(value))
	}
	card := agterm.ReviewCard{ReviewPlace: agterm.ReviewPlace{Path: m[1]}}
	if m[3] != "" {
		var err error
		if card.First, err = strconv.Atoi(m[3]); err == nil {
			if card.Last = card.First; m[4] != "" {
				card.Last, err = strconv.Atoi(m[4])
			}
		}
		if err != nil || card.First < 1 || card.Last < card.First {
			return agterm.ReviewCard{}, BadUsage("--at %q has no valid lines", firstLine(value))
		}
		switch card.Side = m[2]; {
		case inFolder && card.Side != "":
			return agterm.ReviewCard{}, BadUsage("--at %q: a folder has no lines before a change", firstLine(value))
		case !inFolder && card.Side == "":
			card.Side = "new"
		}
	}
	q, err := questionAt(value, m[5])
	if err != nil {
		return agterm.ReviewCard{}, err
	}
	card.Text, card.Recommended = q.Text, q.Recommended
	for _, option := range q.Options {
		card.Options = append(card.Options, strings.TrimSpace(strings.TrimSuffix(option, store.RecommendedMark)))
	}
	return card, nil
}
