package demo

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// Story plays the router and the agents for a video, while somebody uses the page. Each step comes when it is asked for,
// and fails if the user has not done what it answers to.
type Story struct {
	f     *filler
	steps []scene
}

type scene struct {
	name string
	do   func(*filler) error
}

type script struct {
	before []step // sample work from before the video
	inbox  bool
	scenes []scene
}

const (
	shop          = "web/shop"
	checkoutTitle = "Skip weekends at checkout"
	checkoutText  = "Checkout promises Sunday delivery. Skip weekends."
	// approveWithNotes is the answer to the plan that the user picks in the video.
	approveWithNotes = "Approve with my notes"
)

var checkoutSteps = []string{"Reproduce a Friday order", "Plan the delivery days", "Skip weekends", "Final review"}

// checkoutPlan fits on the page without scrolling.
const checkoutPlan = `# Checkout delivery dates

Count two delivery days after the order.

## Tests

Test a weekday order.

Test an order after the cutoff.
`

// others are the tasks that run beside the one of the video.
var others = []step{
	start(47, shop, "Upgrade the test browser", "update the browser that the tests use to the current version"),
	stage(46, 1, "waiting", "The full test run in CI takes about half an hour", 45),
	start(21, shop, "Try the new image format", "try AVIF for the product pictures, is it worth it?"),
	stage(20, 2, "analyzing", "Converting 200 pictures to compare them", 20),
}

var stories = map[string]script{
	"main": {before: others, scenes: []scene{
		{"form", func(f *filler) error {
			return f.prepareForm(checkoutText, checkoutTitle, "Count two delivery days. Which days count?")
		}},
		{"start", func(f *filler) error {
			return f.startSubmitted(3, checkoutTitle, "Write a plan before you implement anything", "let another agent review your changes")
		}},
		live("analyzing", stage(0, 3, "analyzing", "Reproducing a Friday order", 20), plan(0, 3, 0, checkoutSteps...)),
		live("planning", stage(0, 3, "planning", "Checking delivery days", 15), plan(0, 3, 1, checkoutSteps...)),
		live("ask", review(0, 3, store.Document{Name: "delivery.md", Kind: store.DocumentMarkdown, Body: checkoutPlan, Questions: []store.DocumentQuestion{
			{From: 3, To: 3, Text: "Which days count?", Options: []string{"Monday to Friday", "Monday to Saturday"}},
		}}, "Is this plan right? It has one question for you.", approveWithNotes, "Change the plan first")),
		{"approved", func(f *filler) error {
			return f.approved(3, approveWithNotes, "Monday to Friday", "Test Friday at noon too.")
		}},
		live("implementing", stage(0, 3, "implementing", "Skipping weekends", 8), plan(0, 3, 2, checkoutSteps...)),
		live("reviewing", stage(0, 3, "reviewing", "Checking Friday orders", 3), plan(0, 3, 3, checkoutSteps...)),
		live("finish", plan(0, 3, 4, checkoutSteps...), result(3, "**Friday noon → Tuesday**, not Sunday.\n\nWeekday tests pass. Final review complete.")),
		live("close", closeSession(3)),
	}},
	"follow-up": {before: append(slices.Clone(others),
		start(16, shop, checkoutTitle, checkoutText),
		stage(4, 3, "reviewing", "Checking Friday orders", 3),
		plan(4, 3, 3, checkoutSteps...),
	), scenes: []scene{
		live("propose", propose(0, 3, shop, "Explain weekend delivery on product pages",
			"The checkout skips weekends now. Say the same on the product pages:\n\n\"We deliver Monday to Friday.\"")),
		live("finish", plan(0, 3, 4, checkoutSteps...), result(3, "**Friday noon → Tuesday**, not Sunday.\n\nWeekday tests pass. Final review complete.")),
		{"start", func(f *filler) error {
			return f.startSubmitted(4, "Explain weekend delivery on product pages", "We deliver Monday to Friday.")
		}},
		live("analyzing", stage(0, 4, "analyzing", "Checking product page copy", 10)),
	}},
	"review": {before: others, inbox: true},
}

// Stories returns the names of the stories.
func Stories() []string {
	names := []string{}
	for name := range stories {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// NewStory fills a new database with what the video starts with. dir and root are as for Fill.
func NewStory(ctx context.Context, s *store.Store, dir, root, name string) (*Story, error) {
	script, ok := stories[name]
	if !ok {
		return nil, fmt.Errorf("no story %q, there are: %s", name, strings.Join(Stories(), ", "))
	}
	f, err := fill(ctx, s, dir, root, script.before)
	if err != nil {
		return nil, err
	}
	if script.inbox {
		err = f.inbox()
	}
	return &Story{f, script.scenes}, err
}

// Play does the next step, which must be the named one.
func (s *Story) Play(name string) error {
	if len(s.steps) == 0 {
		return fmt.Errorf("%s: the story is over", name)
	}
	if next := s.steps[0].name; next != name {
		return fmt.Errorf("%s: the next step is %s", name, next)
	}
	if err := s.steps[0].do(s.f); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	s.steps = s.steps[1:]
	return nil
}

func live(name string, steps ...step) scene {
	return scene{name, func(f *filler) error {
		for _, step := range steps {
			if err := step.do(f); err != nil {
				return err
			}
		}
		return nil
	}}
}

// prepareForm lets the router make a form from what the user has written on the page.
func (f *filler) prepareForm(want, title, detail string) error {
	d, err := f.paste(f.router)
	if err != nil {
		return err
	}
	if err := contains(d.Text, want); err != nil {
		return err
	}
	if _, err := f.store.StartTurn(f.ctx, f.router, d.Text, "prompt"); err != nil {
		return err
	}
	if _, err := f.store.AddForm(f.ctx, f.router, d.MessageID, title, filepath.Join(f.root, shop), nil, detail); err != nil {
		return err
	}
	if err := f.store.Done(f.ctx, f.router, d.MessageID); err != nil {
		return err
	}
	return f.store.EndTurn(f.ctx, f.router, "", 0)
}

// startSubmitted starts the agent of a task that the user has submitted on the page.
func (f *filler) startSubmitted(task int64, title string, want ...string) error {
	t, err := f.store.Task(f.ctx, task)
	if err != nil {
		return err
	}
	if t.Title != title {
		return fmt.Errorf("task %d is %q, not %q", task, t.Title, title)
	}
	var prompt string
	if f.agents[task], prompt, err = f.run(task); err != nil {
		return err
	}
	return contains(prompt, want...)
}

// approved gives an agent the answer that the user has sent on the page.
func (f *filler) approved(task int64, want ...string) error {
	d, err := f.paste(f.agents[task])
	if err != nil {
		return err
	}
	if err := contains(d.Text, want...); err != nil {
		return err
	}
	_, err = f.store.StartTurn(f.ctx, f.agents[task], d.Text, "prompt")
	return err
}

func contains(text string, want ...string) error {
	for _, w := range want {
		if !strings.Contains(text, w) {
			return fmt.Errorf("the user's text has no %q: %q", w, text)
		}
	}
	return nil
}

// result ends the work of an agent. The user has not checked it yet.
func result(task int64, text string) step {
	return step{0, func(f *filler) error {
		if err := f.store.Finish(f.ctx, f.agents[task], text, store.ResultGood); err != nil {
			return err
		}
		return f.store.EndTurn(f.ctx, f.agents[task], "", 0)
	}}
}

// closeSession is what the hub does after the user's click on Done.
func closeSession(task int64) step {
	return step{0, func(f *filler) error {
		t, err := f.store.Task(f.ctx, task)
		if err != nil {
			return err
		}
		if t.ToCheck {
			return fmt.Errorf("the user has not confirmed task %d", task)
		}
		c := f.agents[task]
		if err := f.end(c); err != nil {
			return err
		}
		return f.store.ForgetSession(f.ctx, task, "session-"+c.RunID)
	}}
}
