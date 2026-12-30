package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Side is the side of a diff.
type Side string

// The sides.
const (
	Left  Side = "LEFT"  // removed lines
	Right Side = "RIGHT" // added and unchanged lines
)

// Comment is a comment of a review at lines of the diff. GitHub refuses one at a line that its diff does not show.
type Comment struct {
	Path      string `json:"path"`
	Body      string `json:"body"`
	Line      int    `json:"line"` // the last one
	Side      Side   `json:"side"`
	StartLine int    `json:"start_line,omitempty"` // 0 for a single line
	StartSide Side   `json:"start_side,omitempty"`
}

// Parts returns owner/name of the repository and the number of a pull request.
func Parts(address string) (repository, number string, err error) {
	parts := pullURL.FindStringSubmatch(address)
	if parts == nil {
		return "", "", fmt.Errorf("%q is not a pull request", address)
	}
	return parts[1] + "/" + parts[2], parts[3], nil
}

// Base returns the branch into which a pull request goes.
func (c Client) Base(ctx context.Context, env map[string]string, address string) (string, error) {
	repository, number, err := Parts(address)
	if err != nil {
		return "", err
	}
	out, err := c.run(ctx, env, "api", "--hostname", host, "repos/"+repository+"/pulls/"+number)
	if err != nil {
		return "", err
	}
	var pull struct{ Base struct{ Ref string } }
	if err := json.Unmarshal([]byte(out), &pull); err != nil {
		return "", fmt.Errorf("read the answer of gh: %w", err)
	}
	if pull.Base.Ref == "" {
		return "", errors.New("GitHub did not return the base branch")
	}
	return pull.Base.Ref, nil
}

// Review sends one review with all comments, or none of them, and returns its address. It neither approves nor asks for
// changes. commit is the one that the user has seen.
func (c Client) Review(ctx context.Context, env map[string]string, address, commit, body string, comments []Comment) (string, error) {
	return c.review(ctx, env, address, map[string]any{"commit_id": commit, "event": "COMMENT", "body": body, "comments": append([]Comment{}, comments...)})
}

// Approve approves a pull request at a commit.
func (c Client) Approve(ctx context.Context, env map[string]string, address, commit string) error {
	_, err := c.review(ctx, env, address, map[string]any{"commit_id": commit, "event": "APPROVE"})
	return err
}

func (c Client) review(ctx context.Context, env map[string]string, address string, content map[string]any) (string, error) {
	repository, number, err := Parts(address)
	if err != nil {
		return "", err
	}
	review, err := json.Marshal(content)
	if err != nil {
		return "", fmt.Errorf("write the review: %w", err)
	}
	out, err := c.runWith(ctx, env, string(review), "api", "--hostname", host, "--method", "POST", "repos/"+repository+"/pulls/"+number+"/reviews", "--input", "-")
	if err != nil {
		return "", err
	}
	var sent struct {
		URL string `json:"html_url"`
	}
	if err := json.Unmarshal([]byte(out), &sent); err != nil {
		return "", fmt.Errorf("read the answer of gh: %w", err)
	}
	return sent.URL, nil
}

// Description returns what the author wrote about a pull request, as markdown.
func (c Client) Description(ctx context.Context, env map[string]string, address string) (string, error) {
	return c.run(ctx, env, "pr", "view", address, "--json", "body", "--jq", ".body")
}

// SetDraft makes a pull request a draft, or marks it as ready for review.
func (c Client) SetDraft(ctx context.Context, env map[string]string, address string, draft bool) error {
	args := []string{"pr", "ready", address}
	if draft {
		args = append(args, "--undo")
	}
	_, err := c.run(ctx, env, args...)
	return err
}
