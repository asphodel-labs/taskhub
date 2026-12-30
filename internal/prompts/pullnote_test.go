package prompts

import (
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestPullNote(t *testing.T) {
	const url = "https://github.com/o/r/pull/7"
	bob, eve := store.PullCommit{ID: "a", Author: "bob"}, store.Remark{Author: "eve"}
	for name, tt := range map[string]struct {
		review bool
		news   store.PullNews
		want   []string
	}{
		"own": {false, store.PullNews{Commits: []store.PullCommit{bob, bob}, Remarks: []store.Remark{eve, {Author: "copilot", Review: true}, {Review: true}}},
			[]string{url, "- 2 new commits by bob\n", "- 1 comment by eve\n", "- 2 reviews by copilot (", "Prepare a local fix", "do not push it"}},
		"review": {true, store.PullNews{Commits: []store.PullCommit{{ID: "b"}}, Replaced: true, Checks: "failed"},
			[]string{"- new commits, perhaps after a force-push\n", "its checks fail now", "earlier findings", "Change no code", "report the stage waiting again, without --until"}},
		"closed":   {true, store.PullNews{State: "closed"}, []string{"- it was closed without a merge\n", "so finish the task"}},
		"reopened": {true, store.PullNews{State: "reopened"}, []string{"- it was reopened", "earlier findings"}},
	} {
		got := PullNote(store.Follow{URL: url, Review: tt.review}, tt.news)
		for _, want := range append(tt.want, "only after the user has agreed") {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q is not in %s", name, want, got)
			}
		}
		if !FitsContext(got) {
			t.Errorf("%s: too long", name)
		}
	}
}
