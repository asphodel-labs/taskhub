package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// inboxQuery finds the open items that wait for the user, at most 100 for each reason. The search for discussions does not
// know @me: it finds those of strangers.
const inboxQuery = `query($review:String!,$assigned:String!,$mentioned:String!,$discussions:String!){` +
	`review:search(type:ISSUE,first:100,query:$review){nodes{...item}} ` +
	`assigned:search(type:ISSUE,first:100,query:$assigned){nodes{...item}} ` +
	`mentioned:search(type:ISSUE,first:100,query:$mentioned){nodes{...item}} ` +
	`discussions:search(type:DISCUSSION,first:100,query:$discussions){nodes{...item}}} ` +
	inboxItem

const inboxItem = `fragment item on SearchResultItem{__typename ` +
	`... on PullRequest{id isDraft state url title updatedAt author{__typename login} labels(first:20){nodes{name}} repository{nameWithOwner}} ` +
	`... on Issue{url title updatedAt author{__typename login} labels(first:20){nodes{name}} repository{nameWithOwner}} ` +
	`... on Discussion{url title updatedAt author{__typename login} labels(first:20){nodes{name}} repository{nameWithOwner}}}`

// openQuery finds all open pull requests of the repositories, page by page.
const openQuery = `query($open:String!,$after:String){open:search(type:ISSUE,first:100,after:$after,query:$open){` +
	`pageInfo{hasNextPage endCursor} nodes{...item}}} ` + inboxItem

const openPages = 5 // of 100 pull requests

type found struct {
	PageInfo struct {
		HasNextPage bool
		EndCursor   string
	}
	Nodes []struct {
		Typename  string `json:"__typename"`
		URL       string
		Title     string
		UpdatedAt time.Time
		IsDraft   bool
		// the next ones only for a pull request
		ID     string
		State  string
		Author *struct { // null if the account was deleted
			Typename string `json:"__typename"`
			Login    string
		}
		Labels     struct{ Nodes []struct{ Name string } }
		Repository struct{ NameWithOwner string }
	}
}

var kinds = map[string]store.InboxKind{"PullRequest": store.InboxPull, "Issue": store.InboxIssue, "Discussion": store.InboxDiscussion}

// Inbox returns the open items in the given repositories that wait for the user of the account, and the other open pull
// requests there, but no pull request of that user. repositories comes from Repositories, env from Environ.
func (c Client) Inbox(ctx context.Context, env, repositories map[string]string) ([]store.InboxItem, error) {
	var who struct {
		Data struct{ Viewer struct{ Login string } }
	}
	if err := c.graphql(ctx, env, &who, "query={viewer{login}}"); err != nil {
		return nil, err
	}
	login := who.Data.Viewer.Login
	if login == "" {
		return nil, errors.New("GitHub did not return the name of the account")
	}
	const open = "is:open archived:false sort:updated-desc "
	var answer struct {
		Data struct{ Review, Assigned, Mentioned, Discussions found }
	}
	err := c.graphql(ctx, env, &answer, "query="+inboxQuery,
		"review="+open+"is:pr review-requested:"+login,
		"assigned="+open+"assignee:"+login,
		"mentioned="+open+"mentions:"+login+" -author:"+login,
		"discussions="+open+"mentions:"+login+" -author:"+login)
	if err != nil {
		return nil, err
	}
	others, err := c.openPulls(ctx, env, open, repositories)
	if err != nil {
		return nil, err
	}
	var items []store.InboxItem
	var ids []string // of the items on GitHub
	seen := map[string]bool{}
	for _, search := range []struct {
		reason store.InboxReason
		found  found
	}{{store.InboxReview, answer.Data.Review}, {store.InboxAssigned, answer.Data.Assigned},
		{store.InboxMentioned, answer.Data.Mentioned}, {store.InboxMentioned, answer.Data.Discussions}, {store.InboxOpen, others}} {
		for _, n := range search.found.Nodes {
			project := repositories[strings.ToLower(n.Repository.NameWithOwner)]
			if project == "" || seen[n.URL] {
				continue
			}
			seen[n.URL] = true
			if n.Typename == "PullRequest" && n.Author != nil && strings.EqualFold(n.Author.Login, login) {
				continue
			}
			if n.State != "" && n.State != store.PullOpen { // the search can still find what was merged a moment ago
				continue
			}
			item := store.InboxItem{URL: n.URL, Kind: kinds[n.Typename], Reason: search.reason, Title: n.Title, ProjectPath: project, UpdatedAt: n.UpdatedAt.UnixMilli(), Draft: n.IsDraft}
			if n.Author != nil {
				item.Author, item.Bot = n.Author.Login, n.Author.Typename == "Bot"
			}
			for _, label := range n.Labels.Nodes {
				item.Labels = append(item.Labels, label.Name)
			}
			items, ids = append(items, item), append(ids, n.ID)
		}
	}
	c.addStatus(ctx, env, items, ids)
	return items, nil
}

// openPulls returns the open pull requests of the repositories, the last changed ones first. GitHub leaves out a repository
// that the account cannot see.
func (c Client) openPulls(ctx context.Context, env map[string]string, open string, repositories map[string]string) (all found, err error) {
	search := open + "is:pr"
	for _, name := range slices.Sorted(maps.Keys(repositories)) {
		search += " repo:" + name
	}
	fields := []string{"query=" + openQuery, "open=" + search}
	for range openPages {
		var answer struct{ Data struct{ Open found } }
		if err := c.graphql(ctx, env, &answer, fields...); err != nil {
			return all, err
		}
		page := answer.Data.Open
		all.Nodes = append(all.Nodes, page.Nodes...)
		if !page.PageInfo.HasNextPage {
			break
		}
		fields = []string{fields[0], fields[1], "after=" + page.PageInfo.EndCursor}
	}
	return all, nil
}

// graphql sends a query with its variables, each as name=value, and reads the answer into v.
func (c Client) graphql(ctx context.Context, env map[string]string, v any, fields ...string) error {
	args := []string{"api", "graphql", "--hostname", host}
	for _, field := range fields {
		args = append(args, "-f", field)
	}
	out, err := c.run(ctx, env, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		return fmt.Errorf("read the answer of gh: %w", err)
	}
	return nil
}
