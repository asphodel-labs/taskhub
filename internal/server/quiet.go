package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	codeAge     = time.Minute     // how long the answers of git are used
	codeTimeout = 5 * time.Second // for all projects; the page waits 8 s for this and treeTimeout
	treeTimeout = 2 * time.Second
)

// quietJSON is the last day on which a task was finished. The page shows it in Stats, and when nothing is open.
type quietJSON struct {
	From    int64      `json:"from"` // midnight
	EndedAt int64      `json:"ended_at"`
	Done    int        `json:"done"`
	Failed  int        `json:"failed"` // the part of done that failed
	Spans   []spanJSON `json:"spans"`
	Code    []codeJSON `json:"code"`
	// Sessions are those of tasks that are open now, null if agterm gave no answer; the hub's log has the reason.
	Sessions    *int `json:"sessions"`
	MaxSessions int  `json:"max_sessions"`
}

type spanJSON struct {
	Task    int64  `json:"task"`
	Title   string `json:"title"`
	Project string `json:"project"`
	Stage   string `json:"stage"` // empty before the agent has reported one
	From    int64  `json:"from"`
	To      int64  `json:"to"`
}

// codeJSON is what everyone has changed on the main branch of a project.
type codeJSON struct {
	Project string `json:"project"`
	Commits int    `json:"commits"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Failed  bool   `json:"failed"` // git gave no answer; the hub's log has the reason
}

// codeCache keeps the answers of git: each text that the user types changes the revision, and the page asks again.
type codeCache struct {
	key  string
	at   time.Time
	list []codeJSON
}

func (s *Server) quiet(r *http.Request) (any, string, error) {
	day, revision, err := s.Store.LastDay(r.Context(), time.Local)
	if err != nil {
		return nil, "", err
	}
	out := quietJSON{From: day.From, EndedAt: day.EndedAt, Done: day.Done, Failed: day.Failed, Spans: []spanJSON{}, MaxSessions: s.Hub.MaxSessions}
	for _, span := range day.Spans {
		out.Spans = append(out.Spans, spanJSON{Task: span.TaskID, Title: span.Title, Project: s.project(span.ProjectPath), Stage: span.Stage, From: span.From, To: span.To})
	}
	if out.Sessions, err = s.openSessions(r.Context()); err != nil {
		return nil, "", err
	}
	out.Code, err = s.code(r.Context(), day)
	return out, etag(revision, time.Now().Add(codeAge).UnixMilli()), err // a commit does not change the revision
}

// openSessions counts the sessions of tasks that agterm has open, as the engine does for the limit. The database alone
// also has some that are gone.
func (s *Server) openSessions(ctx context.Context) (*int, error) {
	saved, err := s.Store.TaskSessions(ctx)
	if err != nil {
		return nil, err
	}
	limit, cancel := context.WithTimeout(ctx, treeTimeout)
	defer cancel()
	tree, err := s.Window.Tree(limit)
	if ctx.Err() != nil {
		return nil, ctx.Err() // the page is gone
	}
	if err != nil {
		s.Report(fmt.Errorf("count the open sessions: %w", err))
		return nil, nil
	}
	open := 0
	for id := range saved {
		if _, ok := tree.Local(id); ok {
			open++
		}
	}
	return &open, nil
}

// code returns the changes of the day in the projects that had work on it.
func (s *Server) code(ctx context.Context, day store.Day) ([]codeJSON, error) {
	var paths []string
	for _, span := range day.Spans {
		if !slices.Contains(paths, span.ProjectPath) {
			paths = append(paths, span.ProjectPath)
		}
	}
	key := fmt.Sprint(day.From, strings.Join(paths, "\n"))
	s.codeMu.Lock()
	defer s.codeMu.Unlock()
	if s.lastCode.key == key && time.Since(s.lastCode.at) < codeAge {
		return s.lastCode.list, nil
	}
	list := []codeJSON{}
	if s.Git == nil {
		return list, nil
	}
	limit, cancel := context.WithTimeout(ctx, codeTimeout)
	defer cancel()
	for _, path := range paths {
		c, err := git.OnMain(limit, s.Git, path, time.UnixMilli(day.From), time.UnixMilli(day.To))
		if ctx.Err() != nil {
			return nil, ctx.Err() // the page is gone
		}
		if err != nil {
			s.Report(fmt.Errorf("read the changes in the code: %w", err))
		}
		if err != nil || c.Commits > 0 {
			list = append(list, codeJSON{Project: s.project(path), Commits: c.Commits, Added: c.Added, Removed: c.Removed, Failed: err != nil})
		}
	}
	s.lastCode = codeCache{key: key, at: time.Now(), list: list}
	return list, nil
}
