package github

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// parts answers for the pull requests of a request, but fails for the one that has P0.
type parts struct{ calls atomic.Int32 }

func (p *parts) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	p.calls.Add(1)
	query := args[len(args)-1]
	if strings.Contains(query, `"P0"`) {
		return "", "gh: HTTP 502", 1, nil
	}
	var nodes []string
	for i := range 60 {
		if id := fmt.Sprintf(`"P%d"`, i); strings.Contains(query, id) {
			nodes = append(nodes, `{"id":`+id+`,"mergeable":"MERGEABLE"}`)
		}
	}
	return `{"data":{"nodes":[null,` + strings.Join(nodes, ",") + `]}}`, "", 0, nil
}

func TestStatusInParts(t *testing.T) {
	items, ids := make([]store.InboxItem, 61), make([]string, 61) // the last one is an issue
	for i := range 60 {
		ids[i] = fmt.Sprintf("P%d", i)
	}
	p := &parts{}
	Client{Runner: p}.addStatus(t.Context(), nil, items, ids)
	if p.calls.Load() != 6 {
		t.Errorf("%d requests, want 6", p.calls.Load())
	}
	for i, item := range items {
		if got, want := item.Mergeable != "", i >= statusPart && i < 60; got != want {
			t.Errorf("item %d has a status: %v, want %v", i, got, want)
		}
	}
}

func TestReviewOf(t *testing.T) {
	given := func(states ...string) (r reviews) {
		for _, s := range states {
			r.Nodes = append(r.Nodes, struct{ State string }{s})
		}
		return r
	}
	for _, c := range []struct {
		decision string
		given    reviews
		want     string
	}{{"REVIEW_REQUIRED", given("APPROVED"), "REVIEW_REQUIRED"}, {"", given("APPROVED"), "APPROVED"}, {"", given("APPROVED", "CHANGES_REQUESTED"), "CHANGES_REQUESTED"}, {"", given(), ""}} {
		if got := reviewOf(c.decision, c.given); got != c.want {
			t.Errorf("reviewOf(%q, %v) = %q, want %q", c.decision, c.given, got, c.want)
		}
	}
}
