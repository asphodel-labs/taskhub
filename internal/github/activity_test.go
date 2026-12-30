package github

import (
	"reflect"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestActivity(t *testing.T) {
	const at = "2030-01-02T03:04:05Z"
	const ms = 1893553445000
	answer := func(latest, reviews string) string {
		return `{"data":{"repository":{"pullRequest":{"state":"OPEN","viewerLatestReview":` + latest + `,
			"commits":{"nodes":[{"commit":{"oid":"a","author":{"user":{"login":"bob"}}}},{"commit":{"oid":"b","author":{"user":null}}},
				{"commit":{"oid":"c","author":{"user":{"login":"me","isViewer":true}}}},{"commit":{"oid":"d","author":{"user":{"login":"renovate[bot]"}}}}]},
			"last":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]},
			"comments":{"nodes":[{"createdAt":"` + at + `","author":{"__typename":"User","login":"bob"}},{"createdAt":"` + at + `","author":{"__typename":"Bot","login":"coverage"}},{"createdAt":"` + at + `","author":null}]},
			"reviews":{"nodes":[` + reviews + `]}}}}}`
	}
	bot := `{"state":"COMMENTED","submittedAt":"` + at + `","author":{"__typename":"Bot","login":"copilot"}}`
	p := &threadPages{answers: map[string]string{"": answer(`{"state":"PENDING"}`, bot+`,{"state":"PENDING","submittedAt":null,"viewerDidAuthor":true,"author":{"__typename":"User","login":"me"}}`)}}
	want := store.PullActivity{Checks: "FAILURE",
		Commits: []store.PullCommit{{ID: "a", Author: "bob"}, {ID: "b"}, {ID: "c", Author: "me", Skip: true}, {ID: "d", Author: "renovate[bot]", Skip: true}},
		Remarks: []store.Remark{{Author: "bob", At: ms}, {At: ms}, {Author: "copilot", Review: true, At: ms}}}
	got, err := Client{Runner: p}.Activity(t.Context(), nil, address)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("activity = %+v, %v\nwant %+v", got, err, want)
	}
	if !strings.Contains(p.calls[0], `"number":7`) {
		t.Errorf("call = %s", p.calls[0])
	}
	for name, text := range map[string]string{"review": answer(`{"state":"CHANGES_REQUESTED"}`, ""),
		"comment": answer("null", `{"state":"COMMENTED","submittedAt":"`+at+`","viewerDidAuthor":true,"author":{"__typename":"User","login":"me"}}`)} {
		p.answers[""] = text
		if got, err := (Client{Runner: p}).Activity(t.Context(), nil, address); err != nil || !got.Wrote || len(got.Remarks) != 2 {
			t.Errorf("after a %s of the user = %+v, %v", name, got, err)
		}
	}
	p.answers[""] = strings.Replace(answer("null", ""), `"OPEN"`, `"CLOSED"`, 1)
	if got, err := (Client{Runner: p}).Activity(t.Context(), nil, address); err != nil || !got.Closed || got.Merged {
		t.Errorf("a closed one = %+v, %v", got, err)
	}
	p.answers[""] = `{"data":{"repository":{"pullRequest":null}}}`
	if _, err := (Client{Runner: p}).Activity(t.Context(), nil, address); err == nil {
		t.Error("a pull request that is not there gave no error")
	}
}
