package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/pullreview"
	"github.com/asphodel-labs/taskhub/internal/store"
)

type changesJSON struct {
	URL   string            `json:"url"`
	Title string            `json:"title"`
	User  string            `json:"user"` // the account that writes on GitHub
	Base  string            `json:"base"` // this and the next one are the commits that are compared
	Head  string            `json:"head"`
	Files []changedFileJSON `json:"files"`
	Notes []pullNoteJSON    `json:"notes"`
	threadsJSON
}

type threadsJSON struct {
	Pending string       `json:"pending"` // the address of a review that the user has not finished on GitHub, or empty
	Threads []threadJSON `json:"threads"`
}

type changedFileJSON struct {
	Path    string `json:"path"` // this and the next ones as in pullreview.File
	Old     string `json:"old"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary"`
	OldMode string `json:"old_mode"`
	NewMode string `json:"new_mode"`
}

type threadJSON struct {
	ID        string        `json:"id"`
	Path      string        `json:"path"`
	Side      github.Side   `json:"side"`
	Line      int           `json:"line"` // 0 if its lines are gone, or for a whole file
	StartLine int           `json:"start_line"`
	Resolved  bool          `json:"resolved"`
	Outdated  bool          `json:"outdated"`
	CanReply  bool          `json:"can_reply"`
	CanSwitch bool          `json:"can_switch"`
	Comments  []commentJSON `json:"comments"`
}

type commentJSON struct {
	ID      int64  `json:"id"`
	URL     string `json:"url"`
	Author  string `json:"author"`
	HTML    string `json:"html"`
	At      int64  `json:"at"`
	Pending bool   `json:"pending"`
}

type pullNoteJSON struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Side      string `json:"side"`
	Line      int    `json:"line"`
	StartLine int    `json:"start_line"`
	Quote     string `json:"quote"`
	Text      string `json:"text"`
	Version   int64  `json:"version"`
	Fits      bool   `json:"fits"`    // its lines are in the changes, as the user saw them
	Hidden    bool   `json:"hidden"`  // its lines are as the user saw them, but GitHub does not show them. Also for a whole file
	Attempt   string `json:"attempt"` // the review with which it was sent, or empty
	Sending   bool   `json:"sending"` // that review is on its way. Otherwise it may have arrived
}

type hunkJSON struct {
	Section string    `json:"section"`
	Rows    []rowJSON `json:"rows"`
}

type rowJSON struct {
	Old       int    `json:"o,omitempty"`
	New       int    `json:"n,omitempty"`
	HTML      string `json:"h"`
	NoNewline bool   `json:"e,omitempty"`
}

// pullPlace is a pull request and the folder of a clone.
type pullPlace struct{ url, project string }

type findPull func(*http.Request) (pullPlace, error)

func (s *Server) taskChanges(r *http.Request) (pullPlace, error) {
	id, err := pathID(r)
	if err != nil {
		return pullPlace{}, err
	}
	p, err := s.Store.Pull(r.Context(), id)
	return pullPlace{p.URL, p.ProjectPath}, err
}

func (s *Server) inboxChanges(r *http.Request) (pullPlace, error) {
	item, err := s.pullItem(r)
	return pullPlace{item.URL, item.ProjectPath}, err
}

// of makes an action for the pull request that a request names.
func (s *Server) of(find findPull, do func(*http.Request, pullPlace) (any, error)) action {
	return func(r *http.Request) (any, error) {
		at, err := find(r)
		if err != nil {
			return nil, err
		}
		if s.Changes == nil {
			return nil, status(http.StatusConflict, "this hub does not use GitHub")
		}
		return do(r, at)
	}
}

// onGitHub returns what calls GitHub, with its environment.
func (s *Server) onGitHub(ctx context.Context) (github.Client, map[string]string, error) {
	c := s.GitHub
	c.Runner = s.Changes
	env, err := c.Environ(ctx)
	return c, env, gitHubFailed(err)
}

func gitHubFailed(err error) error {
	if err == nil {
		return nil
	}
	return status(http.StatusBadGateway, err.Error())
}

// fetchChanges fetches an open pull request, and lists its files.
func (s *Server) fetchChanges(ctx context.Context, at pullPlace) (c github.Client, d github.Discussion, diff pullreview.Diff, files []pullreview.File, err error) {
	c, env, err := s.onGitHub(ctx)
	if err != nil {
		return c, d, diff, nil, err
	}
	if d, err = c.Discussion(ctx, env, at.url); err != nil {
		return c, d, diff, nil, gitHubFailed(err)
	}
	if d.State != store.PullOpen {
		return c, d, diff, nil, status(http.StatusConflict, "this pull request is not open any more")
	}
	base, head, err := pullreview.Commits(ctx, s.Changes, env, at.project, at.url, d.Base)
	if err != nil {
		return c, d, diff, nil, gitHubFailed(err)
	}
	diff = pullreview.Diff{Runner: s.Changes, Project: at.project, Base: base, Head: head}
	files, err = diff.Files(ctx)
	return c, d, diff, files, gitHubFailed(err)
}

// changes fetches a pull request and returns what the page shows first. The lines of a file come from changedFile.
func (s *Server) changes(r *http.Request, at pullPlace) (any, error) {
	ctx := r.Context()
	c, d, diff, files, err := s.fetchChanges(ctx, at)
	if err != nil {
		return nil, err
	}
	out := changesJSON{URL: at.url, Title: d.Title, User: c.User, Base: diff.Base, Head: diff.Head, Files: []changedFileJSON{}}
	for _, f := range files {
		out.Files = append(out.Files, changedFileJSON(f))
	}
	if out.threadsJSON, err = toThreads(d); err != nil {
		return nil, err
	}
	notes, err := s.Store.PullNotes(ctx, at.url)
	if err != nil {
		return nil, err
	}
	out.Notes, err = s.placeNotes(ctx, diff, files, notes)
	return out, err
}

// placeNotes says of each note whether its lines are in the changes, as the user saw them.
func (s *Server) placeNotes(ctx context.Context, diff pullreview.Diff, files []pullreview.File, notes []store.PullNote) ([]pullNoteJSON, error) {
	hunks, changed := map[string][]pullreview.Hunk{}, map[string]pullreview.File{}
	for _, f := range files {
		for _, n := range notes {
			if n.Path == f.Path {
				changed[f.Path] = f
			}
			if _, known := hunks[f.Path]; n.Path == f.Path && !known {
				var err error
				if hunks[f.Path], _, err = diff.Hunks(ctx, f.Path, f.Old); err != nil {
					return nil, gitHubFailed(err)
				}
			}
		}
	}
	placed := []pullNoteJSON{}
	for _, n := range notes {
		text, shown := pullreview.Lines(hunks[n.Path], github.Side(n.Side), n.StartLine, n.Line)
		f, hidden := changed[n.Path]
		if hidden = hidden && !shown; hidden && n.Line > 0 {
			text, hidden = diff.FileLines(ctx, f, github.Side(n.Side), n.StartLine, n.Line)
			hidden = hidden && text == n.Quote
		}
		placed = append(placed, pullNoteJSON{ID: n.ID, Path: n.Path, Side: n.Side, Line: n.Line, StartLine: n.StartLine, Quote: n.Quote, Text: n.Text,
			Version: n.Version, Fits: shown && text == n.Quote, Hidden: hidden, Attempt: n.Attempt})
	}
	s.reviewMu.Lock()
	defer s.reviewMu.Unlock()
	for i := range placed {
		placed[i].Sending = s.reviews[placed[i].Attempt]
	}
	return placed, nil
}

// commentOrCode finds the comments of HTML, which GitHub does not show: templates have hints for the author in them.
// It also finds code, where GitHub shows them.
var commentOrCode = regexp.MustCompile("(?s)<!--.*?-->|```.*?```|`[^`\n]+`")

func withoutComments(source string) string {
	return commentOrCode.ReplaceAllStringFunc(source, func(found string) string {
		if strings.HasPrefix(found, "`") {
			return found
		}
		return ""
	})
}

// description reads the description of a pull request, open or not.
func (s *Server) description(r *http.Request, at pullPlace) (any, error) {
	c, env, err := s.onGitHub(r.Context())
	if err != nil {
		return nil, err
	}
	text, err := c.Description(r.Context(), env, at.url)
	if err != nil {
		return nil, gitHubFailed(err)
	}
	var html bytes.Buffer // without buttons for files, as in toThreads
	if err := markdown.Convert([]byte(withoutComments(text)), &html); err != nil {
		return nil, fmt.Errorf("render the description: %w", err)
	}
	return struct {
		HTML string `json:"html"`
	}{html.String()}, nil
}

func toThreads(d github.Discussion) (threadsJSON, error) {
	out := threadsJSON{Pending: d.Pending, Threads: []threadJSON{}}
	for _, t := range d.Threads {
		thread := threadJSON{ID: t.ID, Path: t.Path, Side: t.Side, Line: t.Line, StartLine: t.StartLine, Resolved: t.Resolved, Outdated: t.Outdated,
			CanSwitch: t.CanSwitch, Comments: []commentJSON{}}
		for _, c := range t.Comments {
			var html bytes.Buffer // without the names of files that toHTML makes into buttons: these words are from others
			if err := markdown.Convert([]byte(c.Body), &html); err != nil {
				return out, fmt.Errorf("render a comment: %w", err)
			}
			thread.Comments = append(thread.Comments, commentJSON{ID: c.ID, URL: github.CommentURL(c.URL), Author: c.Author, HTML: html.String(), At: c.CreatedAt.UnixMilli(), Pending: c.Pending})
		}
		thread.CanReply = t.CanReply && len(t.Comments) > 0 && t.Comments[0].ID != 0 && !t.Comments[0].Pending
		out.Threads = append(out.Threads, thread)
	}
	return out, nil
}

// changedFile returns the lines of one file between the two commits that changes has returned.
func (s *Server) changedFile(r *http.Request, at pullPlace) (any, error) {
	q := r.URL.Query()
	diff := pullreview.Diff{Runner: s.Changes, Project: at.project, Base: q.Get("base"), Head: q.Get("head")}
	hunks, tooLarge, err := diff.Hunks(r.Context(), q.Get("path"), q.Get("old"))
	if err != nil {
		return nil, gitHubFailed(err)
	}
	diff.Color(r.Context(), q.Get("path"), q.Get("old"), hunks)
	out := struct {
		Hunks    []hunkJSON `json:"hunks"`
		TooLarge bool       `json:"too_large"`
	}{[]hunkJSON{}, tooLarge}
	for _, h := range hunks {
		rows := make([]rowJSON, len(h.Rows))
		for i, row := range h.Rows {
			rows[i] = rowJSON{row.Old, row.New, row.HTML, row.NoNewline}
		}
		out.Hunks = append(out.Hunks, hunkJSON{h.Section, rows})
	}
	return out, nil
}

func (s *Server) threads(r *http.Request, at pullPlace) (any, error) {
	c, env, err := s.onGitHub(r.Context())
	if err != nil {
		return nil, err
	}
	d, err := c.Discussion(r.Context(), env, at.url)
	if err != nil {
		return nil, gitHubFailed(err)
	}
	return toThreads(d)
}

// ready returns a client if the user can write reviews now. While another review is not finished, GitHub refuses them or adds
// them to that one.
func (s *Server) ready(ctx context.Context, at pullPlace) (c github.Client, env map[string]string, d github.Discussion, err error) {
	if c, env, err = s.onGitHub(ctx); err != nil {
		return c, env, d, err
	}
	if d, err = c.Discussion(ctx, env, at.url); err != nil {
		return c, env, d, gitHubFailed(err)
	}
	if d.State != store.PullOpen {
		return c, env, d, status(http.StatusConflict, "this pull request is not open any more")
	}
	if d.Pending != "" {
		return c, env, d, status(http.StatusConflict, "you have a review on GitHub that is not finished; submit or discard it there first")
	}
	return c, env, d, nil
}

func (s *Server) replyThread(r *http.Request, at pullPlace) (any, error) {
	var in struct {
		Comment int64  `json:"comment"` // the first one of the thread
		Text    string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Comment <= 0 || strings.TrimSpace(in.Text) == "" {
		return nil, status(http.StatusBadRequest, "the comment or the text is missing")
	}
	ctx := context.WithoutCancel(r.Context()) // a page that closes must not leave it open whether this was sent
	c, env, _, err := s.ready(ctx, at)
	if err != nil {
		return nil, err
	}
	err = c.Reply(ctx, env, at.url, in.Comment, in.Text)
	if err != nil && !errors.Is(err, github.ErrRefused) {
		err = fmt.Errorf("the reply may have arrived, look at the thread before you send it again: %w", err)
	}
	return nil, gitHubFailed(err)
}

func (s *Server) resolveThread(r *http.Request, _ pullPlace) (any, error) {
	var in struct {
		Thread   string `json:"thread"`
		Resolved bool   `json:"resolved"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Thread == "" {
		return nil, status(http.StatusBadRequest, "the thread is missing")
	}
	ctx := context.WithoutCancel(r.Context())
	c, env, err := s.onGitHub(ctx)
	if err != nil {
		return nil, err
	}
	return nil, gitHubFailed(c.Resolve(ctx, env, in.Thread, in.Resolved))
}

// savePullNote keeps a note while the user writes it. An empty text deletes it.
func (s *Server) savePullNote(r *http.Request, at pullPlace) (any, error) {
	var in struct {
		ID        string      `json:"id"`
		Text      string      `json:"text"`
		Page      string      `json:"page"` // this and the next two as in store.PullNoteWrite
		Number    int64       `json:"number"`
		Seen      int64       `json:"seen"`
		Base      string      `json:"base"` // the commits between which the user saw the lines
		Head      string      `json:"head"`
		Path      string      `json:"path"`
		Old       string      `json:"old"`
		Side      github.Side `json:"side"`
		Line      int         `json:"line"`
		StartLine int         `json:"start_line"`
		Quote     *string     `json:"quote"` // the lines, if the hub gave them to the page; a copy of a note keeps them
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.ID == "" || in.Page == "" || in.Side != github.Left && in.Side != github.Right {
		return nil, status(http.StatusBadRequest, "the note is not complete")
	}
	note := store.PullNote{ID: in.ID, Path: in.Path, Side: string(in.Side), Line: in.Line, StartLine: in.StartLine, Text: in.Text}
	if in.Quote != nil {
		note.Quote = *in.Quote
	} else if in.Seen == 0 && strings.TrimSpace(in.Text) != "" {
		hunks, _, err := pullreview.Diff{Runner: s.Changes, Project: at.project, Base: in.Base, Head: in.Head}.Hunks(r.Context(), in.Path, in.Old)
		if err != nil {
			return nil, gitHubFailed(err)
		}
		var shown bool
		if note.Quote, shown = pullreview.Lines(hunks, in.Side, in.StartLine, in.Line); !shown {
			return nil, status(http.StatusBadRequest, "these lines are not in one change")
		}
	}
	version, err := s.Store.SavePullNote(r.Context(), at.url, note, store.PullNoteWrite{Page: in.Page, Number: in.Number, Seen: in.Seen})
	return map[string]int64{"version": version}, err
}

// sendPullNotes sends notes to GitHub as one review, exactly those that the user has confirmed.
func (s *Server) sendPullNotes(r *http.Request, at pullPlace) (any, error) {
	var in struct {
		Base  string `json:"base"`
		Head  string `json:"head"`
		Notes []struct {
			ID      string `json:"id"`
			Version int64  `json:"version"`
			InText  bool   `json:"in_text"` // it goes into the text of the review, because GitHub does not show its lines
		} `json:"notes"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if len(in.Notes) == 0 {
		return nil, status(http.StatusBadRequest, "there are no notes to send")
	}
	ctx := context.WithoutCancel(r.Context()) // a page that closes must not leave it open whether this was sent
	c, env, d, err := s.ready(ctx, at)
	if err != nil {
		return nil, err
	}
	base, head, err := pullreview.Commits(ctx, s.Changes, env, at.project, at.url, d.Base)
	if err != nil {
		return nil, gitHubFailed(err)
	}
	if base != in.Base || head != in.Head {
		return nil, status(http.StatusConflict, "the pull request has other commits now; refresh, and look at your notes again")
	}
	diff := pullreview.Diff{Runner: s.Changes, Project: at.project, Base: in.Base, Head: in.Head}
	files, err := diff.Files(ctx)
	if err != nil {
		return nil, gitHubFailed(err)
	}
	saved, err := s.Store.PullNotes(ctx, at.url)
	if err != nil {
		return nil, err
	}
	placed, err := s.placeNotes(ctx, diff, files, saved)
	if err != nil {
		return nil, err
	}
	known := map[string]pullNoteJSON{}
	for _, n := range placed {
		known[n.ID] = n
	}
	versions := map[string]int64{}
	var comments []github.Comment
	var body []string
	for _, want := range in.Notes {
		n, ok := known[want.ID]
		if !ok || n.Version != want.Version || n.Attempt != "" || !want.InText && !n.Fits {
			return nil, store.ErrNotesChanged
		}
		versions[n.ID] = n.Version
		comment := github.Comment{Path: n.Path, Body: n.Text, Side: github.Side(n.Side), Line: n.Line}
		if n.StartLine < n.Line {
			comment.StartLine, comment.StartSide = n.StartLine, comment.Side
		}
		if want.InText {
			body = append(body, "`"+pullreview.Place(comment)+"`: "+n.Text)
		} else {
			comments = append(comments, comment)
		}
	}

	attempt := rand.Text()
	s.onItsWay(attempt, true) // before the notes have it: the page must not ask whether they have arrived
	defer s.onItsWay(attempt, false)
	if err := s.Store.ClaimPullNotes(ctx, at.url, attempt, versions); err != nil {
		return nil, err
	}
	address, err := c.Review(ctx, env, at.url, in.Head, strings.Join(body, "\n\n"), comments)
	if err != nil && !errors.Is(err, github.ErrRefused) {
		s.Report(fmt.Errorf("send a review: %w", err))
		return nil, status(http.StatusBadGateway, "it is not known whether GitHub has got your notes: "+err.Error())
	}
	if ended := s.Store.EndPullNotes(ctx, at.url, attempt, err != nil); err == nil && ended != nil {
		return nil, ended
	}
	if err != nil {
		return nil, gitHubFailed(err)
	}
	return map[string]string{"url": github.CommentURL(address)}, nil
}

func (s *Server) onItsWay(attempt string, is bool) {
	s.reviewMu.Lock()
	defer s.reviewMu.Unlock()
	if is {
		s.reviews[attempt] = true
	} else {
		delete(s.reviews, attempt)
	}
}

// decidePullNotes ends a review that may have arrived: its notes are deleted, or can be sent again.
func (s *Server) decidePullNotes(r *http.Request, at pullPlace) (any, error) {
	var in struct {
		Attempt string `json:"attempt"`
		Again   bool   `json:"again"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	s.reviewMu.Lock()
	sending := s.reviews[in.Attempt]
	s.reviewMu.Unlock()
	if sending {
		return nil, status(http.StatusConflict, "this review is still on its way")
	}
	return nil, s.Store.EndPullNotes(r.Context(), at.url, in.Attempt, in.Again)
}
