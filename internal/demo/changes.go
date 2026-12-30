package demo

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	zero     = "0000000000000000000000000000000000000000"
	baseName = "1111111111111111111111111111111111111111"
	headName = "2222222222222222222222222222222222222222"
	sums     = 1200 // lines of the large file
)

//go:embed pull/before.txt
var deliveryBefore string

//go:embed pull/after.txt
var deliveryAfter string

//go:embed pull/delivery.patch
var deliveryPatch string

const datesPatch = "@@ -1 +1,5 @@\n-Dates\n+# Dates\n+\n+The cart shows the day of delivery.\n+\n+- No delivery on weekends, see `cart/delivery.go`\n"

type demoComment struct {
	ID        string            `json:"fullDatabaseId"`
	URL       string            `json:"url"`
	State     string            `json:"state"`
	CreatedAt time.Time         `json:"createdAt"`
	Body      string            `json:"body"`
	Author    map[string]string `json:"author"`
}

type demoThread struct {
	id, path, side string
	line           int
	resolved       bool
	comments       []demoComment
}

// Changes takes the place of git and gh for the changes of a pull request: each one of the demo has the same. Threads keep
// what the user does with them. Nothing is sent.
type Changes struct {
	mu      sync.Mutex
	threads []demoThread
	number  int
}

func (c *Changes) comment(author, body string, ago time.Duration) demoComment {
	c.number++
	return demoComment{ID: fmt.Sprint(c.number), State: "SUBMITTED", CreatedAt: time.Now().Add(-ago), Body: body, Author: map[string]string{"login": author}}
}

// Run answers the commands of the packages github and pullreview.
func (c *Changes) Run(_ context.Context, stdin, name string, args ...string) (string, string, int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.threads == nil {
		c.threads = []demoThread{
			{"T1", "cart/delivery.go", "RIGHT", 21, false, []demoComment{c.comment("jonas", "Does this also skip **holidays**?\n\n```go\nif !Weekend(day) && !Holiday(day) {\n```", 3*time.Hour), c.comment("mira", "Not yet. The shop has no list of them.", 2*time.Hour)}},
			{"T2", "cart/delivery.go", "RIGHT", 37, true, []demoComment{c.comment("lena", "The name of the day would help here.", 26*time.Hour), c.comment("mira", "Done.", 25*time.Hour)}},
			{"T3", "docs/dates.md", "RIGHT", 0, false, []demoComment{c.comment("renovate", "This line was about the old page.", 30*time.Hour)}},
		}
	}
	call := strings.Join(args, " ")
	if name == "gh" {
		return c.gh(call, stdin), "", 0, nil
	}
	switch {
	case slices.Contains(args, "rev-parse"):
		return headName, "", 0, nil
	case slices.Contains(args, "merge-base"):
		return baseName, "", 0, nil
	case slices.Contains(args, "--raw"):
		entry := func(modes, status, path string) string {
			return ":" + modes + " " + zero + " " + zero + " " + status + "\x00" + path + "\x00"
		}
		return entry("100644 100755", "M", "build.sh") + entry("100644 100644", "M", "cart/delivery.go") + entry("100644 100644", "M", "docs/dates.md") + entry("000000 100644", "A", "go.sum") + entry("100644 100644", "M", "logo.png") +
			fmt.Sprintf("0\t0\tbuild.sh\x0010\t3\tcart/delivery.go\x005\t1\tdocs/dates.md\x00%d\t0\tgo.sum\x00-\t-\tlogo.png\x00", sums), "", 0, nil
	case slices.Contains(args, "diff"):
		return demoPatch(args[len(args)-1]), "", 0, nil
	case slices.Contains(args, "cat-file") && strings.HasSuffix(call, ":cart/delivery.go"):
		text := deliveryAfter
		if strings.Contains(call, baseName) {
			text = deliveryBefore
		}
		if slices.Contains(args, "-s") {
			text = fmt.Sprint(len(text))
		}
		return text, "", 0, nil
	case slices.Contains(args, "cat-file"):
		return "", "", 1, nil
	}
	return "", "", 0, nil
}

func demoPatch(path string) string {
	switch path {
	case "cart/delivery.go":
		return deliveryPatch
	case "docs/dates.md":
		return datesPatch
	case "go.sum":
		var b strings.Builder
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", sums)
		for i := range sums {
			fmt.Fprintf(&b, "+example.com/library/%d v1.0.%d h1:0000000000000000000000000000000000000000000=\n", i/2, i%7)
		}
		return b.String()
	}
	return ""
}

func (c *Changes) gh(call, stdin string) string {
	var in struct {
		Query     string
		Variables struct{ ID string }
		Body      string
	}
	_ = json.Unmarshal([]byte(stdin), &in) // empty for the login
	switch {
	case strings.HasPrefix(call, "auth"):
		return "demo"
	case strings.HasPrefix(call, "pr view"):
		return "## Why\n\nCustomers ask when their order **arrives**.\n\n## What\n\n- The cart shows the day of delivery.\n- No delivery on weekends, see `cart/delivery.go`.\n"
	case strings.Contains(call, "/replies"):
		for i := range c.threads {
			if strings.Contains(call, "/comments/"+c.threads[i].comments[0].ID+"/") {
				c.threads[i].comments = append(c.threads[i].comments, c.comment(User, in.Body, 0))
			}
		}
		return "{}"
	case strings.Contains(call, "/reviews"):
		return "{}"
	case strings.Contains(in.Query, "ReviewThread("):
		for i := range c.threads {
			if c.threads[i].id == in.Variables.ID {
				c.threads[i].resolved = strings.Contains(in.Query, "{resolve")
			}
		}
		return "{}"
	}
	nodes := []any{}
	for _, t := range c.threads {
		nodes = append(nodes, map[string]any{"id": t.id, "path": t.path, "diffSide": t.side, "line": t.line, "isResolved": t.resolved, "isOutdated": t.line == 0,
			"viewerCanReply": true, "viewerCanResolve": true, "viewerCanUnresolve": true, "comments": map[string]any{"nodes": t.comments}})
	}
	answer, _ := json.Marshal(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{ // it has no value that JSON lacks
		"title": "Show the delivery date in the cart", "state": "OPEN", "headRefOid": headName, "baseRefName": "main", "reviewThreads": map[string]any{"nodes": nodes}}}}})
	return string(answer)
}
