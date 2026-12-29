package github

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// GitHub needs seconds to work out the status of many pull requests, and stops after about 10. So the inbox reads it apart
// from its list, in small parts, see docs/checks.md.
const (
	statusPart  = 10 // pull requests in a request
	statusCalls = 4  // requests at once
)

// reviewFields are for reviewOf. Only reviews of those who can write to the repository count, as in reviewDecision.
const reviewFields = `reviewDecision latestOpinionatedReviews(first:50,writersOnly:true){nodes{state}} `

type reviews struct{ Nodes []struct{ State string } }

// reviewOf returns the decision of GitHub. There is none if the repository requires no review; then the reviews decide.
func reviewOf(decision string, given reviews) string {
	if decision != "" {
		return decision
	}
	for _, state := range []string{"CHANGES_REQUESTED", "APPROVED"} {
		if slices.ContainsFunc(given.Nodes, func(r struct{ State string }) bool { return r.State == state }) {
			return state
		}
	}
	return ""
}

// addStatus reads how the pull requests are. ids has the one of each item, empty for others than a pull request. If GitHub
// does not answer for some, their status stays empty: the list is worth more than the status.
func (c Client) addStatus(ctx context.Context, env map[string]string, items []store.InboxItem, ids []string) {
	at := map[string]int{}
	var asked []string
	for i, id := range ids {
		if id != "" {
			at[id] = i
			asked = append(asked, fmt.Sprintf("%q", id))
		}
	}
	var wait sync.WaitGroup
	free := make(chan struct{}, statusCalls)
	for part := range slices.Chunk(asked, statusPart) {
		wait.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			var answer struct {
				Data struct {
					Nodes []struct {
						ID                       string
						Mergeable                string
						ReviewDecision           string
						LatestOpinionatedReviews reviews
						IsInMergeQueue           bool
						Commits                  struct {
							Nodes []struct {
								Commit struct{ StatusCheckRollup *struct{ State string } }
							}
						}
					}
				}
			}
			if err := c.graphql(ctx, env, &answer, `query={nodes(ids:[`+strings.Join(part, ",")+`]){... on PullRequest{id mergeable isInMergeQueue `+reviewFields+
				`commits(last:1){nodes{commit{statusCheckRollup{state}}}}}}}`); err != nil {
				return
			}
			for _, n := range answer.Data.Nodes {
				i, ok := at[n.ID]
				if !ok { // null: it is gone
					continue
				}
				item := &items[i] // no other request has it
				item.Mergeable, item.Review, item.Queued = n.Mergeable, reviewOf(n.ReviewDecision, n.LatestOpinionatedReviews), n.IsInMergeQueue
				for _, node := range n.Commits.Nodes {
					if node.Commit.StatusCheckRollup != nil {
						item.Checks = node.Commit.StatusCheckRollup.State
					}
				}
			}
		})
	}
	wait.Wait()
}
