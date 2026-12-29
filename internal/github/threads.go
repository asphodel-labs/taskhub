package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	threadFields = `id path isResolved isOutdated line startLine diffSide viewerCanReply viewerCanResolve viewerCanUnresolve ` +
		`comments(first:100,after:$comments){` + commentFields + `}`
	commentFields = `pageInfo{hasNextPage endCursor} nodes{fullDatabaseId url state createdAt body author{login}}`

	discussionQuery = `query($owner:String!,$name:String!,$number:Int!,$after:String,$comments:String){viewer{login} repository(owner:$owner,name:$name){pullRequest(number:$number){` +
		`title state headRefOid baseRefName reviews(first:1,states:PENDING){nodes{url}} ` +
		`reviewThreads(first:50,after:$after){pageInfo{hasNextPage endCursor} nodes{` + threadFields + `}}}}}`
	commentsQuery = `query($id:ID!,$comments:String){node(id:$id){... on PullRequestReviewThread{comments(first:100,after:$comments){` + commentFields + `}}}}`
	resolveQuery  = `mutation($id:ID!){resolveReviewThread(input:{threadId:$id}){thread{isResolved}}}`
	reopenQuery   = `mutation($id:ID!){unresolveReviewThread(input:{threadId:$id}){thread{isResolved}}}`
)

// Discussion is what a pull request is now, with the threads at its lines.
type Discussion struct {
	Title   string
	State   string // as in store.PullStatus
	Head    string // the last commit
	Base    string // the branch into which it goes
	Pending string // the address of a review that the user has not finished on GitHub, or ""
	Threads []Thread
}

// Thread is a thread of comments at lines of the changes, or at a whole file.
type Thread struct {
	ID        string
	Path      string
	Side      Side
	Line      int // the last one; 0 if its lines are gone, or for a whole file
	StartLine int // 0 for a single line
	Resolved  bool
	Outdated  bool
	CanReply  bool
	CanSwitch bool // resolve it, or open it again
	Comments  []ThreadComment
}

// ThreadComment is one comment of a thread.
type ThreadComment struct {
	ID        int64
	URL       string
	Author    string // "" if the account was deleted
	Body      string // markdown
	CreatedAt time.Time
	Pending   bool // in a review that the user has not finished: only the user sees it
}

type pageInfo struct {
	HasNextPage bool
	EndCursor   string
}

type commentPage struct {
	PageInfo pageInfo
	Nodes    []struct {
		FullDatabaseID json.Number `json:"fullDatabaseId"`
		URL            string
		State          string
		CreatedAt      time.Time
		Body           string
		Author         *struct{ Login string }
	}
}

// Discussion reads a pull request with all its threads. env comes from Environ.
func (c Client) Discussion(ctx context.Context, env map[string]string, address string) (d Discussion, err error) {
	parts := pullURL.FindStringSubmatch(address)
	if parts == nil {
		return d, fmt.Errorf("%q is not a pull request", address)
	}
	for after := ""; ; {
		var answer struct {
			Data struct {
				Repository struct {
					PullRequest *struct {
						Title, State, HeadRefOid, BaseRefName string
						Reviews                               struct{ Nodes []struct{ URL string } }
						ReviewThreads                         struct {
							PageInfo pageInfo
							Nodes    []struct {
								ID, Path                                             string
								DiffSide                                             Side
								Line, StartLine                                      int
								IsResolved, IsOutdated                               bool
								ViewerCanReply, ViewerCanResolve, ViewerCanUnresolve bool
								Comments                                             commentPage
							}
						}
					}
				}
			}
		}
		if err := c.graphqlTyped(ctx, env, &answer, discussionQuery, map[string]any{"owner": parts[1], "name": parts[2], "number": json.Number(parts[3]), "after": orNull(after)}); err != nil {
			return d, err
		}
		pull := answer.Data.Repository.PullRequest
		if pull == nil {
			return d, errors.New("GitHub did not return the pull request")
		}
		d.Title, d.State, d.Head, d.Base = pull.Title, pull.State, pull.HeadRefOid, pull.BaseRefName
		if len(pull.Reviews.Nodes) > 0 {
			if d.Pending = CommentURL(pull.Reviews.Nodes[0].URL); d.Pending == "" {
				d.Pending = PullURL(address)
			}
		}
		for _, node := range pull.ReviewThreads.Nodes {
			thread := Thread{ID: node.ID, Path: node.Path, Side: node.DiffSide, Line: node.Line, StartLine: node.StartLine, Resolved: node.IsResolved,
				Outdated: node.IsOutdated, CanReply: node.ViewerCanReply, CanSwitch: node.ViewerCanResolve && !node.IsResolved || node.ViewerCanUnresolve && node.IsResolved}
			if thread.Comments, err = c.comments(ctx, env, node.ID, node.Comments); err != nil {
				return d, err
			}
			d.Threads = append(d.Threads, thread)
		}
		if !pull.ReviewThreads.PageInfo.HasNextPage {
			return d, nil
		}
		after = pull.ReviewThreads.PageInfo.EndCursor
	}
}

// comments returns the comments of a page and of all pages after it.
func (c Client) comments(ctx context.Context, env map[string]string, thread string, page commentPage) (all []ThreadComment, err error) {
	for {
		for _, node := range page.Nodes {
			id, _ := node.FullDatabaseID.Int64() // 0 if GitHub gives none; then nobody can reply
			comment := ThreadComment{ID: id, URL: node.URL, Body: node.Body, CreatedAt: node.CreatedAt, Pending: node.State == "PENDING"}
			if node.Author != nil {
				comment.Author = node.Author.Login
			}
			all = append(all, comment)
		}
		if !page.PageInfo.HasNextPage {
			return all, nil
		}
		var answer struct {
			Data struct {
				Node struct{ Comments commentPage }
			}
		}
		if err := c.graphqlTyped(ctx, env, &answer, commentsQuery, map[string]any{"id": thread, "comments": page.PageInfo.EndCursor}); err != nil {
			return nil, err
		}
		page = answer.Data.Node.Comments
	}
}

// CommentURL returns the address of a comment or a review, or "" if it is not on github.com.
func CommentURL(address string) string {
	if PullURL(address) == "" {
		return ""
	}
	return address
}

func orNull(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// graphqlTyped sends a query with variables of any type, which are not in the arguments of the command.
func (c Client) graphqlTyped(ctx context.Context, env map[string]string, v any, query string, variables map[string]any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return fmt.Errorf("write the query: %w", err)
	}
	out, err := c.runWith(ctx, env, string(body), "api", "graphql", "--hostname", host, "--input", "-")
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		return fmt.Errorf("read the answer of gh: %w", err)
	}
	return nil
}

// Reply adds a comment to a thread. comment is the number of the first one in it.
func (c Client) Reply(ctx context.Context, env map[string]string, address string, comment int64, text string) error {
	repository, number, err := Parts(address)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"body": text})
	if err != nil {
		return fmt.Errorf("write the reply: %w", err)
	}
	_, err = c.runWith(ctx, env, string(body), "api", "--hostname", host, "--method", "POST",
		fmt.Sprintf("repos/%s/pulls/%s/comments/%d/replies", repository, number, comment), "--input", "-")
	return err
}

// Resolve marks a thread as resolved, or opens it again.
func (c Client) Resolve(ctx context.Context, env map[string]string, thread string, resolved bool) error {
	query := reopenQuery
	if resolved {
		query = resolveQuery
	}
	return c.graphqlTyped(ctx, env, &struct{}{}, query, map[string]any{"id": thread})
}
