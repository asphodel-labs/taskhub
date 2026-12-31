package store

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

// newsText writes a note as short text.
func newsText(f Follow, n PullNews) string {
	return fmt.Sprintf("review=%v commits=%d replaced=%v remarks=%d checks=%s", f.Review, len(n.Commits), n.Replaced, len(n.Remarks), n.Checks)
}

type followedPull struct {
	t *testing.T
	s *Store
	c Caller
	n int // notes so far
}

func (f *followedPull) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// check saves an activity, and wants this note, or none for an empty text. The agent then gets the note.
func (f *followedPull) check(a PullActivity, want string) {
	f.t.Helper()
	list, err := f.s.DueFollows(f.t.Context(), nowMS())
	f.must(err)
	if len(list) != 1 {
		f.t.Fatalf("%d pull requests are due, want 1", len(list))
	}
	told, err := f.s.SaveActivity(f.t.Context(), list[0], a, newsText)
	f.must(err)
	got := f.notes()
	wanted := 0
	if want != "" {
		wanted = 1
	}
	if told != (want != "") || len(got) != f.n+wanted || told && got[len(got)-1] != want {
		f.t.Errorf("notes = %q, want %q as the next one", got[f.n:], want)
	}
	f.n = len(got)
	mustExec(f.t, f.s, `UPDATE messages SET state = 'delivered' WHERE state = 'queued'`)
}

func (f *followedPull) notes() []string {
	f.t.Helper()
	var texts []string
	_, messages, _, _, err := f.s.Conversation(f.t.Context(), 1)
	f.must(err)
	for _, m := range messages {
		if m.Recipient == ToTask && m.Author == AuthorSystem {
			texts = append(texts, m.Body)
		}
	}
	return texts
}

func (f *followedPull) idle() {
	f.t.Helper()
	f.must(f.s.EndTurn(f.t.Context(), f.c, "", 0))
}

func commits(ids ...string) (list []PullCommit) {
	for _, id := range ids {
		list = append(list, PullCommit{ID: id, Author: "bob"})
	}
	return list
}

func followOwn(t *testing.T) *followedPull {
	t.Helper()
	s := newStore(t)
	f := &followedPull{t: t, s: s, c: activeRun(t, s, newTask(t, s))}
	_, err := s.AddPull(t.Context(), f.c, pullA)
	f.must(err)
	mustExec(t, s, `UPDATE follows SET seen_at = 0`) // the tests write their own times
	return f
}

func followReview(t *testing.T) *followedPull {
	t.Helper()
	s := newStore(t)
	f := &followedPull{t: t, s: s}
	f.must(s.SaveInbox(t.Context(), []InboxItem{{URL: pullB, Kind: InboxPull, Reason: InboxReview, ProjectPath: "/p"}}, ""))
	id, err := s.StartInboxTask(t.Context(), 1, func(InboxItem) (string, string) { return "Review", "Review it" })
	f.must(err)
	f.c = activeRun(t, s, id)
	mustExec(t, s, `UPDATE messages SET state = 'delivered'`)
	return f
}

func TestFollowOwnPull(t *testing.T) {
	f := followOwn(t)
	old := Remark{Author: "bob", At: 10}
	f.check(PullActivity{Commits: commits("a"), Remarks: []Remark{old}, Checks: "FAILURE"}, "") // the first check only remembers
	f.check(PullActivity{Commits: commits("a"), Remarks: []Remark{old}, Checks: "SUCCESS"}, "") // checks count only in a review
	f.check(PullActivity{Commits: commits("a", "b"), Remarks: []Remark{old, {Author: "eve", Review: true, At: 20}}}, "review=false commits=1 replaced=false remarks=1 checks=")
	f.check(PullActivity{Commits: commits("a", "b"), Remarks: []Remark{old, {At: 20}}}, "")

	mine := []PullCommit{{ID: "b"}, {ID: "c", Author: "me", Skip: true}, {ID: "d"}} // d has no known account
	f.check(PullActivity{Commits: mine}, "")
	f.check(PullActivity{Commits: commits("x", "y")}, "review=false commits=1 replaced=true remarks=0 checks=")
	f.check(PullActivity{Commits: []PullCommit{{ID: "z", Author: "me", Skip: true}}}, "") // the agent has replaced them

	// the next note waits until the agent has the one before, and then has everything
	list, err := f.s.DueFollows(t.Context(), nowMS())
	f.must(err)
	for _, ids := range [][]string{{"z", "1"}, {"z", "1", "2"}} {
		_, err := f.s.SaveActivity(t.Context(), list[0], PullActivity{Commits: commits(ids...)}, newsText)
		f.must(err)
	}
	if got := f.notes(); len(got) != f.n+1 {
		t.Errorf("notes = %q, want only one more", got[f.n:])
	}
	f.n++
	mustExec(t, f.s, `UPDATE messages SET state = 'delivered' WHERE state = 'queued'`)
	f.check(PullActivity{Commits: commits("z", "1", "2")}, "review=false commits=1 replaced=false remarks=0 checks=")

	f.check(PullActivity{Merged: true}, "")
	if list, err := f.s.DueFollows(t.Context(), nowMS()); err != nil || len(list) != 0 {
		t.Errorf("due after the merge = %+v, %v", list, err)
	}
	if got := card(t, f.s, 1); got.State != TaskRunning || got.Follows {
		t.Errorf("task = %s, follows = %v", got.State, got.Follows)
	}
}

func TestFollowReview(t *testing.T) {
	f := followReview(t)
	f.check(PullActivity{Commits: commits("a"), Checks: "SUCCESS"}, "")
	f.check(PullActivity{Commits: commits("a", "b"), Checks: "PENDING"}, "") // the user has written nothing yet
	f.check(PullActivity{Commits: commits("a", "b"), Checks: "FAILURE"}, "review=true commits=0 replaced=false remarks=0 checks=failed")
	f.check(PullActivity{Commits: commits("a", "b"), Checks: "ERROR"}, "")
	f.check(PullActivity{Commits: append(commits("a", "b"), PullCommit{ID: "c"}), Checks: "SUCCESS", Wrote: true}, "review=true commits=2 replaced=false remarks=0 checks=passed")
}

func TestFollowEnds(t *testing.T) {
	due := func(f *followedPull, want int) {
		f.t.Helper()
		if list, err := f.s.DueFollows(f.t.Context(), nowMS()); err != nil || len(list) != want {
			f.t.Errorf("due = %+v, %v, want %d", list, err, want)
		}
	}
	news := PullActivity{Commits: commits("a", "b")}
	queue := func(f *followedPull) {
		f.t.Helper()
		f.check(PullActivity{Commits: commits("a")}, "")
		list, err := f.s.DueFollows(f.t.Context(), nowMS())
		f.must(err)
		if told, err := f.s.SaveActivity(f.t.Context(), list[0], news, newsText); err != nil || !told {
			f.t.Fatalf("told = %v, %v", told, err)
		}
	}
	waits := func(f *followedPull) bool {
		f.t.Helper()
		m, _, err := f.s.NextText(f.t.Context(), f.c.RunID)
		f.must(err)
		return m.ID != 0
	}
	t.Run("switched off", func(t *testing.T) {
		f := followOwn(t)
		queue(f)
		f.must(f.s.SetFollow(t.Context(), 1, false))
		due(f, 0)
		if waits(f) {
			t.Error("the note still waits")
		}
		f.must(f.s.SetFollow(t.Context(), 1, true))
		due(f, 1)
		f.n = len(f.notes())
		f.check(news, "review=false commits=1 replaced=false remarks=0 checks=") // the agent never got the first note
		if err := f.s.SetFollow(t.Context(), 9, true); err == nil {
			t.Error("an unknown task gave no error")
		}
	})
	t.Run("done", func(t *testing.T) {
		f := followOwn(t)
		f.must(f.s.Finish(t.Context(), f.c, "ok", ResultGood))
		queue(f) // the user has not confirmed it yet
		if got := task(t, f.s, 1); got.State != TaskDone || got.Result != "ok" {
			t.Errorf("task = %+v, want its result", got)
		}
		confirmTask(t, f.s, 1)
		due(f, 0)
		if waits(f) {
			t.Error("the note still waits")
		}
	})
	t.Run("session closed", func(t *testing.T) {
		f := followOwn(t)
		f.must(f.s.EndRun(t.Context(), f.c.RunID, "", LogRead{Path: "/log"}))
		due(f, 0)
	})
}

func TestMergedReview(t *testing.T) {
	f := followReview(t)
	merged := func(want bool) {
		t.Helper()
		if got, err := f.s.ReviewMerged(t.Context(), 1); err != nil || got != want {
			t.Errorf("merged = %v, %v, want %v", got, err, want)
		}
	}
	startTurn(t, f.s, f.c, "x")
	f.check(PullActivity{Merged: true}, "")
	merged(false) // the agent works
	id, err := f.s.OpenQuestion(t.Context(), f.c, Question{Source: SourceNeed, Text: "Send it?", Options: []string{"Yes"}})
	f.must(err)
	f.idle()
	text, err := f.s.SendText(t.Context(), "", 1, "one more thing", nil)
	f.must(err)
	list, err := f.s.DueFollows(t.Context(), nowMS())
	f.must(err)
	_, err = f.s.SaveActivity(t.Context(), list[0], PullActivity{Merged: true}, newsText)
	f.must(err)
	merged(false) // the user has written
	mustExec(t, f.s, fmt.Sprintf(`UPDATE messages SET state = 'delivered' WHERE id = %d`, text))
	f.check(PullActivity{Merged: true}, "")
	merged(true)
	got := card(t, f.s, 1)
	if got.Reviewed == nil || !got.Reviewed.Merged {
		t.Errorf("reviewed = %+v, want a merged one", got.Reviewed)
	}
	if got.State != TaskDone || got.ToCheck || got.Result != reviewMerged || question(t, f.s, id).State != QuestionClosed {
		t.Errorf("task = %+v", got.Task)
	}
}

// A task that reviews one pull request and has created another goes on after the merge of the first.
func TestMergedReviewWithOwnPull(t *testing.T) {
	f := followReview(t)
	_, err := f.s.AddPull(t.Context(), f.c, pullA)
	f.must(err)
	f.idle()
	list, err := f.s.DueFollows(t.Context(), nowMS())
	f.must(err)
	if len(list) != 2 || !list[1].Review {
		t.Fatalf("follows = %+v", list)
	}
	_, err = f.s.SaveActivity(t.Context(), list[1], PullActivity{Merged: true}, newsText)
	f.must(err)
	list, err = f.s.DueFollows(t.Context(), nowMS())
	if got := task(t, f.s, 1); err != nil || got.State != TaskRunning || len(list) != 1 || list[0].URL != pullA {
		t.Errorf("task = %s, follows = %+v, %v", got.State, list, err)
	}
}

// The note asks for work, so an agent that waited until a time does not count as waiting after it.
func TestFollowNoteEndsWait(t *testing.T) {
	compose := func(m Message, receipt string) (string, bool) { return m.Body + receipt, true }
	for _, idle := range []bool{true, false} {
		f := followOwn(t)
		startTurn(t, f.s, f.c, "x")
		for _, ids := range [][]string{{"a"}, {"a", "b"}} {
			list, err := f.s.DueFollows(t.Context(), nowMS())
			f.must(err)
			_, err = f.s.SaveActivity(t.Context(), list[0], PullActivity{Commits: commits(ids...)}, newsText)
			f.must(err)
		}
		f.must(f.s.SetStageUntil(t.Context(), f.c, "waiting", "for a review", nil, nowMS()+3_600_000))
		if idle {
			f.idle()
			d, err := f.s.ClaimWake(t.Context(), f.c, compose)
			f.must(err)
			startTurn(t, f.s, f.c, d.Text)
		} else if _, err := f.s.ClaimTool(t.Context(), f.c, compose); err != nil { // with the call that reports the wait
			t.Fatal(err)
		}
		if run, err := f.s.Run(t.Context(), f.c.RunID); err != nil || run.WaitTurn == run.TurnNo {
			t.Errorf("idle %v: run = %+v, %v, want no wait", idle, run, err)
		}
	}
}

func TestFirstCheckIsLate(t *testing.T) {
	s := newStore(t)
	f := &followedPull{t: t, s: s, c: activeRun(t, s, newTask(t, s))}
	_, err := s.AddPull(t.Context(), f.c, pullA)
	f.must(err)
	now := nowMS()
	f.check(PullActivity{Commits: commits("a"), Remarks: []Remark{{Author: "eve", At: now - 60_000}, {Author: "bot", Review: true, At: now + 60_000}}},
		"review=false commits=0 replaced=false remarks=1 checks=")
}

// The reason of an item can change after its task was started.
func TestUpgradeFollowsReviews(t *testing.T) {
	dir := t.TempDir()
	s := openBound(t, dir)
	if err := s.SaveInbox(t.Context(), []InboxItem{{URL: pullA, Kind: InboxPull, Reason: InboxAssigned, ProjectPath: "/p"},
		{URL: pullB, Kind: InboxPull, Reason: InboxReview, ProjectPath: "/p"}}, ""); err != nil {
		t.Fatal(err)
	}
	for id := range int64(2) {
		if _, err := s.StartInboxTask(t.Context(), id+1, func(InboxItem) (string, string) { return "t", "x" }); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{`UPDATE inbox SET reason = iif(reason = 'review', 'mentioned', 'open')`, `DROP TRIGGER follow_created`, `DROP TRIGGER follow_review`,
		`DROP TABLE follows`, `ALTER TABLE confirmations DROP COLUMN by_agent`, `DROP TABLE pull_reviews`, `DROP TABLE code_reviews`, `ALTER TABLE tasks DROP COLUMN follow`, `ALTER TABLE pulls DROP COLUMN queued`, `ALTER TABLE tasks DROP COLUMN snoozed_until`, `UPDATE meta SET value = '20' WHERE key = 'schema_version'`} {
		mustExec(t, s, query)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, dir)
	for id, want := range map[int64]bool{1: false, 2: true} {
		if got := card(t, s, id); got.Review != want || got.Follows != want {
			t.Errorf("task %d: review = %v, follows = %v, want %v", id, got.Review, got.Follows, want)
		}
	}
}

func TestReviewWaits(t *testing.T) {
	ctx := t.Context()
	f := followReview(t)
	router := activeRun(t, f.s, 0)
	f.check(PullActivity{Commits: commits("a")}, "")
	startTurn(t, f.s, f.c, "x")
	if err := f.s.Finish(ctx, f.c, "2 findings", ResultGood); !errors.Is(err, ErrReviewOpen) {
		t.Errorf("finish = %v, want a refusal", err)
	}
	silent := func(want bool) {
		t.Helper()
		f.must(f.s.write(ctx, func(tx *sql.Tx) error {
			_, err := silentRun(ctx, tx, 1, nowMS()+1_000_000_000)
			if errors.Is(err, ErrNotSilent) == want {
				t.Errorf("silentRun = %v, want silent %v", err, want)
			}
			return nil
		}))
	}
	paused := func(want int) {
		t.Helper()
		var n int
		f.must(f.s.db.QueryRow(`SELECT count(*) FROM pauses WHERE ended_at IS NULL`).Scan(&n))
		if n != want {
			t.Errorf("%d open pauses, want %d", n, want)
		}
	}
	f.idle() // without a report
	silent(true)
	paused(0)
	run, err := f.s.Run(ctx, f.c.RunID)
	f.must(err)
	if err := f.s.Settle(ctx, router, 1, run.Stop(), MeansResult, "2 findings"); !errors.Is(err, ErrReviewOpen) {
		t.Errorf("settle as result = %v, want a refusal", err)
	}
	f.must(f.s.Settle(ctx, router, 1, run.Stop(), MeansWaiting, "for the author"))
	silent(false)
	paused(1)

	startTurn(t, f.s, f.c, "go on")
	paused(0)
	f.must(f.s.SetStage(ctx, f.c, "waiting", "for the author", nil))
	paused(0)
	f.idle()
	silent(false)
	paused(1)
	f.must(f.s.SetFollow(ctx, 1, false)) // the page says that nothing wakes it
	silent(false)

	startTurn(t, f.s, f.c, "finish it")
	f.must(f.s.Finish(ctx, f.c, "ok", ResultGood)) // nobody follows it
	f.idle()
	paused(1)
	startTurn(t, f.s, f.c, "a prompt that does not reopen the task")
	paused(1)
}

func TestFinishReview(t *testing.T) {
	f := followReview(t)
	f.must(f.s.FinishWith(t.Context(), f.c, "approved", ResultGood, nil, FinishOptions{ReviewOver: true}))
	if got := task(t, f.s, 1); got.State != TaskDone || !got.ToCheck {
		t.Errorf("task = %+v", got)
	}
}

func TestClosedReview(t *testing.T) {
	open := PullActivity{Commits: commits("a")}
	closed := PullActivity{Commits: commits("a"), Closed: true}
	news := func(n PullNews) string { return "state=" + n.State }
	f := followReview(t)
	save := func(a PullActivity, want string) {
		t.Helper()
		list, err := f.s.DueFollows(t.Context(), nowMS())
		f.must(err)
		got := ""
		_, err = f.s.SaveActivity(t.Context(), list[0], a, func(_ Follow, n PullNews) string { got = news(n); return got })
		f.must(err)
		if got != want {
			t.Errorf("note = %q, want %q", got, want)
		}
	}
	delivered := func() { mustExec(t, f.s, `UPDATE messages SET state = 'delivered' WHERE state = 'queued'`) }
	save(open, "")
	save(closed, "state=closed")
	f.must(f.s.SetFollow(t.Context(), 1, false)) // drops the note
	f.must(f.s.SetFollow(t.Context(), 1, true))
	save(closed, "state=closed")
	delivered()
	save(closed, "")
	if got := card(t, f.s, 1); got.Reviewed == nil || !got.Reviewed.Closed {
		t.Errorf("reviewed = %+v, want a closed one", got.Reviewed)
	}
	save(open, "state=reopened")
	delivered()
	if err := f.s.Finish(t.Context(), f.c, "r", ResultGood); !errors.Is(err, ErrReviewOpen) {
		t.Errorf("finish after the reopening = %v", err)
	}
	save(closed, "state=closed")
	delivered()
	f.must(f.s.Finish(t.Context(), f.c, "closed", ResultAnswer))
}
