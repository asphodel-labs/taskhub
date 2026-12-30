// Package github reads pull requests from github.com through the program gh.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	host = "github.com"
	// TokenEnv is the variable from which gh takes a token before any login that it has saved.
	TokenEnv = "GH_TOKEN"

	callTimeout = 15 * time.Second
	maxError    = 300 // characters of an answer of gh that the user sees
)

var (
	pullURL = regexp.MustCompile(`https://github\.com/([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)/pull/([0-9]+)`)
	// createCall matches a shell command that creates a pull request, but not one that only has these words in a text.
	createCall = regexp.MustCompile(`(?m)(?:^|[;&|(])\s*(?:\w+=\S*\s+)*gh\s+pr\s+(?:create|new)\b`)
)

// refused matches what gh prints after an answer that says that GitHub did not do it.
var refused = regexp.MustCompile(`\(HTTP 4[0-9][0-9]\)`)

// ErrRefused is in the error of a call that GitHub has answered and not done. After another error it may have done it.
var ErrRefused = errors.New("GitHub refused it")

type refusal struct{ error }

func (refusal) Is(target error) bool { return target == ErrRefused }

const query = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){` +
	`mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed autoMergeAllowed viewerDefaultMergeMethod pullRequest(number:$number){` +
	`mergeStateStatus isInMergeQueue isMergeQueueEnabled autoMergeRequest{enabledAt} ` +
	`url title state headRefOid baseRefName baseRepository{defaultBranchRef{name}} isDraft mergeable ` + reviewFields + `closedAt comments{totalCount} reviewThreads(first:100){nodes{isResolved}} ` +
	`commits(last:1){nodes{commit{statusCheckRollup{state contexts(first:1){checkRunCountsByState{state count} statusContextCountsByState{state count}}}}}}}}}`

// Creates says whether a shell command creates a pull request.
func Creates(command string) bool { return createCall.MatchString(command) }

// LastPull returns the address of the last pull request in a text, or "".
func LastPull(text string) string {
	found := pullURL.FindAllString(text, -1)
	if len(found) == 0 {
		return ""
	}
	return found[len(found)-1]
}

// PullURL returns the address of a pull request without what can follow it, such as /files, or "" if it is none.
func PullURL(address string) string {
	at := pullURL.FindStringIndex(address)
	if at == nil || at[0] != 0 || at[1] < len(address) && !strings.ContainsRune("/?#", rune(address[at[1]])) {
		return ""
	}
	return address[:at[1]]
}

// Client calls gh for one hub.
type Client struct {
	Runner execx.Runner
	Env    map[string]string // the environment of the hub
	User   string            // the account to use
}

// Environ returns the environment of the hub, with the token of its account. It fails if gh
// has no login for that account: another one must not be used instead.
func (c Client) Environ(ctx context.Context) (map[string]string, error) {
	env := maps.Clone(c.Env)
	token, err := c.run(ctx, c.Env, "auth", "token", "--hostname", host, "--user", c.User)
	if err != nil {
		return nil, fmt.Errorf("GitHub account %s: %w", c.User, err)
	}
	if token = strings.TrimSpace(token); token == "" {
		return nil, fmt.Errorf("GitHub account %s: gh has no token", c.User)
	}
	if env == nil {
		env = map[string]string{}
	}
	env[TokenEnv] = token
	return env, nil
}

// Pull reads the status of a pull request. env comes from Environ.
func (c Client) Pull(ctx context.Context, env map[string]string, address string) (store.PullStatus, error) {
	p, err := c.PullDetail(ctx, env, address)
	return p.PullStatus, err
}

// PullDetail is the status of a pull request with what decides whether it can be merged.
type PullDetail struct {
	store.PullStatus
	URL         string        // as GitHub writes it, which can differ in case from the address that was asked for
	Commit      string        // the last one
	MergeState  string        // CLEAN, UNSTABLE, HAS_HOOKS, BLOCKED, BEHIND, DIRTY or UNKNOWN
	Running     bool          // a check has not finished. Checks is already FAILURE if another one has failed
	Queue       bool          // its base branch has a merge queue
	AutoMerge   bool          // GitHub merges it as soon as everything required is there
	AutoAllowed bool          // the repository allows that
	Methods     []MergeMethod // that the repository allows
	Method      MergeMethod   // that GitHub offers the user first
}

// PullDetail reads how a pull request is and whether it can be merged. env comes from Environ.
func (c Client) PullDetail(ctx context.Context, env map[string]string, address string) (p PullDetail, err error) {
	parts := pullURL.FindStringSubmatch(address)
	if parts == nil {
		return p, fmt.Errorf("%q is not a pull request", address)
	}
	out, err := c.run(ctx, env, "api", "graphql", "--hostname", host, "-f", "owner="+parts[1], "-f", "name="+parts[2], "-F", "number="+parts[3], "-f", "query="+query)
	if err != nil {
		return p, err
	}
	var answer struct {
		Data struct {
			Repository struct {
				MergeCommitAllowed       bool
				SquashMergeAllowed       bool
				RebaseMergeAllowed       bool
				AutoMergeAllowed         bool
				ViewerDefaultMergeMethod MergeMethod
				PullRequest              *struct {
					MergeStateStatus         string
					IsInMergeQueue           bool
					IsMergeQueueEnabled      bool
					AutoMergeRequest         *struct{ EnabledAt time.Time }
					URL                      string
					Title                    string
					State                    string
					HeadRefOid               string
					BaseRefName              string
					BaseRepository           *struct{ DefaultBranchRef *struct{ Name string } }
					IsDraft                  bool
					Mergeable                string
					ReviewDecision           string
					LatestOpinionatedReviews reviews
					ClosedAt                 *time.Time
					Comments                 struct{ TotalCount int }
					ReviewThreads            struct{ Nodes []struct{ IsResolved bool } }
					Commits                  struct {
						Nodes []struct {
							Commit struct {
								StatusCheckRollup *struct {
									State    string
									Contexts struct{ CheckRunCountsByState, StatusContextCountsByState []checkCount }
								}
							}
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		return p, fmt.Errorf("read the answer of gh: %w", err)
	}
	pull := answer.Data.Repository.PullRequest
	if pull == nil {
		return p, errors.New("GitHub did not return the pull request")
	}
	repository := answer.Data.Repository
	p = PullDetail{PullStatus: store.PullStatus{Title: pull.Title, State: pull.State, Draft: pull.IsDraft, Mergeable: pull.Mergeable, Review: reviewOf(pull.ReviewDecision, pull.LatestOpinionatedReviews),
		Comments: pull.Comments.TotalCount, Queued: pull.IsInMergeQueue}, URL: pull.URL, Commit: pull.HeadRefOid, MergeState: pull.MergeStateStatus, Queue: pull.IsMergeQueueEnabled,
		AutoMerge: pull.AutoMergeRequest != nil, AutoAllowed: repository.AutoMergeAllowed, Method: repository.ViewerDefaultMergeMethod}
	for _, one := range []struct {
		allowed bool
		method  MergeMethod
	}{{repository.MergeCommitAllowed, MergeCommit}, {repository.SquashMergeAllowed, MergeSquash}, {repository.RebaseMergeAllowed, MergeRebase}} {
		if one.allowed {
			p.Methods = append(p.Methods, one.method)
		}
	}
	if base := pull.BaseRepository; base != nil && base.DefaultBranchRef != nil && base.DefaultBranchRef.Name == pull.BaseRefName {
		p.LastCommit = pull.HeadRefOid
	}
	if pull.ClosedAt != nil {
		p.ClosedAt = pull.ClosedAt.UnixMilli()
	}
	for _, thread := range pull.ReviewThreads.Nodes {
		if !thread.IsResolved {
			p.Unresolved++
		}
	}
	for _, node := range pull.Commits.Nodes {
		if node.Commit.StatusCheckRollup != nil {
			checks := node.Commit.StatusCheckRollup
			p.Checks = checks.State
			p.Running = slices.ContainsFunc(slices.Concat(checks.Contexts.CheckRunCountsByState, checks.Contexts.StatusContextCountsByState), checkCount.running)
		}
	}
	return p, nil
}

// checkCount says how many checks have a state.
type checkCount struct {
	State string
	Count int
}

func (c checkCount) running() bool {
	return c.Count > 0 && slices.Contains([]string{"EXPECTED", "IN_PROGRESS", "PENDING", "QUEUED", "WAITING"}, c.State)
}

// run returns what gh prints. An error has the reason that gh gives.
func (c Client) run(ctx context.Context, env map[string]string, args ...string) (string, error) {
	return c.runWith(ctx, env, "", args...)
}

func (c Client) runWith(ctx context.Context, env map[string]string, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	stdout, stderr, code, err := c.Runner.Run(execx.WithEnv(ctx, env), stdin, "gh", args...)
	if err != nil {
		return "", err
	}
	if code != 0 {
		reason := []rune(strings.TrimPrefix(strings.TrimSpace(stderr), "gh: "))
		err := fmt.Errorf("gh: %s", string(reason[:min(len(reason), maxError)]))
		if refused.MatchString(stderr) {
			err = refusal{err}
		}
		return "", err
	}
	return stdout, nil
}
