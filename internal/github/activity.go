package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// activityQuery reads the last commits and what was written last. A comment at a line is in reviews: GitHub makes a review
// for each one that was not sent with others, also for a reply.
const activityQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){state viewerLatestReview{state} ` +
	`commits(last:50){nodes{commit{oid author{user{login isViewer}}}}} last:commits(last:1){nodes{commit{statusCheckRollup{state}}}} ` +
	`comments(last:50){nodes{createdAt viewerDidAuthor author{__typename login}}} ` +
	`reviews(last:50){nodes{state submittedAt viewerDidAuthor author{__typename login}}}}}}`

type remark struct {
	State                  string
	CreatedAt, SubmittedAt time.Time
	ViewerDidAuthor        bool
	Author                 *struct { // null if the account was deleted
		Typename string `json:"__typename"`
		Login    string
	}
}

// Activity reads what others did in a pull request. env comes from Environ.
func (c Client) Activity(ctx context.Context, env map[string]string, address string) (a store.PullActivity, err error) {
	parts := pullURL.FindStringSubmatch(address)
	if parts == nil {
		return a, fmt.Errorf("%q is not a pull request", address)
	}
	var answer struct {
		Data struct {
			Repository struct {
				PullRequest *struct {
					State              string
					ViewerLatestReview *struct{ State string }
					Commits            struct {
						Nodes []struct {
							Commit struct {
								OID    string
								Author struct {
									User *struct {
										Login    string
										IsViewer bool
									}
								}
							}
						}
					}
					Last struct {
						Nodes []struct {
							Commit struct{ StatusCheckRollup *struct{ State string } }
						}
					}
					Comments, Reviews struct{ Nodes []remark }
				}
			}
		}
	}
	if err := c.graphqlTyped(ctx, env, &answer, activityQuery, map[string]any{"owner": parts[1], "name": parts[2], "number": json.Number(parts[3])}); err != nil {
		return a, err
	}
	pull := answer.Data.Repository.PullRequest
	if pull == nil {
		return a, errors.New("GitHub did not return the pull request")
	}
	a.Merged, a.Closed = pull.State == "MERGED", pull.State == "CLOSED"
	a.Wrote = pull.ViewerLatestReview != nil && pull.ViewerLatestReview.State != "PENDING"
	for _, node := range pull.Commits.Nodes {
		commit := store.PullCommit{ID: node.Commit.OID}
		if user := node.Commit.Author.User; user != nil {
			commit.Author, commit.Skip = user.Login, user.IsViewer || strings.HasSuffix(user.Login, "[bot]")
		}
		a.Commits = append(a.Commits, commit)
	}
	for _, node := range pull.Last.Nodes {
		if node.Commit.StatusCheckRollup != nil {
			a.Checks = node.Commit.StatusCheckRollup.State
		}
	}
	add := func(list []remark, isReview bool) {
		for _, r := range list {
			if r.State == "PENDING" {
				continue
			}
			if r.ViewerDidAuthor {
				a.Wrote = true
				continue
			}
			out := store.Remark{Review: isReview, At: r.CreatedAt.UnixMilli()}
			if isReview {
				out.At = r.SubmittedAt.UnixMilli()
			}
			if r.Author != nil {
				if out.Author = r.Author.Login; r.Author.Typename == "Bot" && !isReview {
					continue
				}
			}
			a.Remarks = append(a.Remarks, out)
		}
	}
	add(pull.Comments.Nodes, false)
	add(pull.Reviews.Nodes, true)
	return a, nil
}
