package store

import (
	"errors"
	"strings"
	"testing"
)

func TestInbox(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	item := func(url string, updated int64) InboxItem {
		return InboxItem{URL: url, Kind: InboxPull, Reason: InboxReview, Title: "T", Author: "a", ProjectPath: "/p", UpdatedAt: updated}
	}
	save := func(failure string, items ...InboxItem) {
		t.Helper()
		if err := s.SaveInbox(ctx, items, failure); err != nil {
			t.Fatal(err)
		}
	}
	inbox := func(want ...string) Inbox {
		t.Helper()
		p, _, err := s.Page(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, i := range p.Inbox.Items {
			got = append(got, i.URL)
		}
		if len(got) != len(want) {
			t.Fatalf("inbox = %q, want %q", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("inbox = %q, want %q", got, want)
			}
		}
		return p.Inbox
	}
	if box := inbox(); box.CheckedAt != 0 {
		t.Errorf("before the first check = %+v", box)
	}
	save("", item(pullA, 1), item(pullB, 2))
	box := inbox(pullB, pullA)
	b, a := box.Items[0].ID, box.Items[1].ID
	save("offline")
	if box := inbox(pullB, pullA); box.Error != "offline" || box.CheckedAt == 0 {
		t.Errorf("after a failure = %+v", box)
	}

	words := func(i InboxItem) (string, string) { return "Review", "Look at " + i.URL }
	first, err := s.StartInboxTask(ctx, a, words)
	again, err2 := s.StartInboxTask(ctx, a, words)
	if err := errors.Join(err, err2); err != nil || first == 0 || first != again {
		t.Fatalf("tasks %d and %d, %v, want the same", first, again, err)
	}
	if _, messages, _, _, err := s.Conversation(ctx, first); err != nil || len(messages) != 1 || messages[0].Body != "Look at "+pullA || messages[0].Author != AuthorUser || messages[0].State != MessageQueued {
		t.Errorf("messages = %+v, %v", messages, err)
	}
	if got := task(t, s, first); !got.Review || got.Title != "Review" || got.ProjectPath != "/p" || got.State != TaskNew {
		t.Errorf("task = %+v", got)
	}

	if err := s.HideInboxItem(ctx, b); err != nil {
		t.Fatal(err)
	}
	save("", item(pullA, 5), item(pullB, 2))
	if box := inbox(pullA); box.Items[0].TaskID != first || box.Items[0].ID != a || box.Error != "" {
		t.Errorf("after a change = %+v", box)
	}
	save("", item(pullB, 3))
	inbox(pullB) // it has changed, and the other one no longer waits
	status := item(pullA, 6)
	status.Mergeable, status.Review, status.Checks, status.Queued = "MERGEABLE", "APPROVED", "PENDING", true
	save("", status, item(pullB, 3))
	if got := inbox(pullA, pullB).Items[0]; got.Mergeable != "MERGEABLE" || got.Review != "APPROVED" || got.Checks != "PENDING" || !got.Queued {
		t.Errorf("status = %+v", got)
	}
	save("", item(pullA, 6), item(pullB, 3))
	if got := inbox(pullA, pullB).Items[0]; got.Mergeable+got.Review+got.Checks != "" || got.Queued {
		t.Errorf("status after a change = %+v", got)
	}
	if box := inbox(pullA, pullB); box.Items[0].TaskID != first || box.Items[0].ID == a {
		t.Errorf("an item that came back = %+v, want a new one with the review that is open", box.Items[0])
	}
	own := item(pullB, 3)
	own.Own = true
	save("", item(pullA, 6), own)
	if box := inbox(pullA); len(box.Own) != 1 || box.Own[0].URL != pullB {
		t.Errorf("own = %+v, want the pull request of the user", box.Own)
	}
	if _, err := s.AddPull(ctx, activeRun(t, s, first), pullB); err != nil {
		t.Fatal(err)
	}
	if box := inbox(pullA); len(box.Own) != 0 {
		t.Errorf("own = %+v, want none that a task has created", box.Own)
	}
	if err := s.SavePull(ctx, 1, PullStatus{State: "CLOSED", ClosedAt: 1}, ""); err != nil {
		t.Fatal(err)
	}
	if due, err := s.DuePulls(ctx, nowMS()); err != nil || len(due) != 1 {
		t.Errorf("due = %+v, %v, want the pull request that was opened again", due, err)
	}
	own.URL = strings.ToUpper(pullB)
	save("", item(pullA, 6), own)
	if box := inbox(pullA); len(box.Own) != 0 {
		t.Errorf("own = %+v, want none whose address differs only in case", box.Own)
	}
	save("", item(pullA, 6))
	if due, err := s.DuePulls(ctx, nowMS()); err != nil || len(due) != 0 {
		t.Errorf("due = %+v, %v, want no closed pull request", due, err)
	}
	_, err = s.StartInboxTask(ctx, a, words)
	if hidden := s.HideInboxItem(ctx, 99); !errors.Is(err, ErrNotFound) || !errors.Is(hidden, ErrNotFound) {
		t.Errorf("unknown items: %v, %v", err, hidden)
	}
}

func TestStartInboxTaskMarksReviews(t *testing.T) {
	s := newStore(t)
	for reason, want := range map[InboxReason]bool{InboxReview: true, InboxOpen: true, InboxAssigned: false, InboxMentioned: false} {
		url := "https://github.com/o/r/pull/" + string(reason)
		if err := s.SaveInbox(t.Context(), []InboxItem{{URL: url, Kind: InboxPull, Reason: reason, Title: "T", ProjectPath: "/p"}}, ""); err != nil {
			t.Fatal(err)
		}
		p, _, err := s.Page(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		id, err := s.StartInboxTask(t.Context(), p.Inbox.Items[0].ID, func(InboxItem) (string, string) { return "t", "a" })
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveInbox(t.Context(), nil, ""); err != nil { // the item is gone, the mark stays
			t.Fatal(err)
		}
		if got := task(t, s, id); got.Review != want {
			t.Errorf("%s: review = %v, want %v", reason, got.Review, want)
		}
	}
}

func TestStartReview(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	start := func(url string, want int64, wantStarted bool) {
		t.Helper()
		id, started, err := s.StartReview(ctx, InboxItem{URL: url, Title: "T", ProjectPath: "/p"}, func(i InboxItem) (string, string) { return i.Title, "Look at " + i.URL })
		if err != nil || id != want || started != wantStarted {
			t.Fatalf("start = %d, %v, %v, want %d, %v", id, started, err, want, wantStarted)
		}
	}
	taskOf := func(want int64) {
		t.Helper()
		if item, err := s.InboxItem(ctx, 1); err != nil || item.TaskID != want {
			t.Errorf("item = %+v, %v, want task %d", item, err, want)
		}
	}
	item := InboxItem{URL: pullB, Kind: InboxPull, Reason: InboxOpen, ProjectPath: "/p"}

	start(pullB, 1, true) // the inbox does not have it yet
	start(strings.ToUpper(pullB), 1, false)
	if got := task(t, s, 1); !got.Review || got.State != TaskNew {
		t.Errorf("task = %+v, want a new review", got)
	}
	must(s.SaveInbox(ctx, []InboxItem{item}, ""))
	taskOf(1)

	c := activeRun(t, s, 1)
	must(s.FinishWith(ctx, c, "Fine", ResultGood, nil, FinishOptions{ReviewOver: true}))
	start(pullB, 1, false) // the user has not checked the result
	must(s.Confirm(ctx, 1, task(t, s, 1).FinishedAt))
	start(strings.ToLower(pullB), 2, true)
	taskOf(2)
	var url string
	must(s.db.QueryRowContext(ctx, `SELECT url FROM follows WHERE task_id = 2 AND review = 1`).Scan(&url))
	if url != pullB {
		t.Errorf("the review follows %s, want the address of the item", url)
	}

	// an item that waits for work offers that, also while a review is open
	must(s.SaveInbox(ctx, []InboxItem{{URL: pullA, Kind: InboxPull, Reason: InboxAssigned, ProjectPath: "/p"}}, ""))
	start(pullA, 3, true)
	must(s.SaveInbox(ctx, []InboxItem{{URL: pullA, Kind: InboxPull, Reason: InboxAssigned, ProjectPath: "/p"}}, ""))
	if got, err := s.InboxItem(ctx, 2); err != nil || got.TaskID != 0 {
		t.Errorf("item = %+v, %v, want no task", got, err)
	}
}
