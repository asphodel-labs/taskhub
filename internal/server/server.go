// Package server gives the hub's page to the browser and takes the user's clicks.
//
// Any web page in the user's browser can send requests to a local port, and here a request can start an
// agent. So each request must name this server as its host and must not come from another site.
package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/images"
	"github.com/asphodel-labs/taskhub/internal/skills"
	"github.com/asphodel-labs/taskhub/internal/store"
	"github.com/asphodel-labs/taskhub/web"
)

const (
	// hubHeader carries the hub's name in every request to /api and in every answer. A page of another
	// site cannot set it without the server's permission, and a page of another hub or demo has another name.
	hubHeader = "X-Taskhub-Hub"

	// contentPolicy lets the page use only what this server gives, and images that the user pastes.
	contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob:; connect-src 'self'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

	maxJSON = 1 << 20 // bytes in the body of a request, except for images

	uploadAge    = 24 * time.Hour // after which an image that was never sent is deleted
	cleanupEvery = time.Hour
	stopTimeout  = 5 * time.Second // for the requests that run when the server stops
)

// Options are what a server works with.
type Options struct {
	Hub     config.Hub
	Store   *store.Store
	DataDir string
	Binary  string // full path of taskhub, checked by prompts.CheckBinary
	Window  *agterm.Window
	Theme   string        // style sheet with the colors of the hub, see package theme; empty: those of style.css
	Wake    func()        // starts a pass of the engine
	Report  func(error)   // gets the failures that the user only sees as "failed"
	GitHub  github.Client // without a Runner nothing is checked
	Git     execx.Runner  // nil: the page shows no changes in the code, branches are not followed, and worktrees stay
	Changes execx.Runner  // runs git and gh for the changes of a pull request
	// Config is the path of the config file; empty: the page has no settings.
	Config string
	// CheckTheme refuses the name of a theme that cannot be used, and Themes returns all names.
	CheckTheme func(name string) error
	Themes     func() ([]string, error)
	// Restart starts the server and the engine again with changed settings, once Run has returned.
	Restart func(config.Hub)
	// Skills returns the skills that an agent has in the folder of a project.
	Skills func(ctx context.Context, dir string) ([]skills.Skill, error)
}

// Server is the HTTP server of one hub.
type Server struct {
	Options
	listener net.Listener
	page     []byte
	// uploadAge is replaced in tests.
	uploadAge time.Duration
	id        string        // another one after each start
	refresh   chan struct{} // asks for a check of the pull requests and the inbox now
	lastRead  atomic.Int64  // when a page asked last, in Unix milliseconds

	mu    sync.Mutex         // also while a key is pressed
	stops map[turn]time.Time // when Esc was pressed, or may have been

	reviewMu sync.Mutex
	reviews  map[string]bool // that are on their way to GitHub now, by their attempt

	diffMu sync.Mutex // held while a review of agterm is opened, or read and saved

	settingsMu sync.Mutex // held while the config file is changed
	restarts   bool       // with other settings, so this server takes no more of them

	codeMu   sync.Mutex // held while git works
	lastCode codeCache
}

// Listen takes a port of this computer that other computers cannot reach.
func Listen(port int) (net.Listener, error) {
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	return l, nil
}

// New returns a server that answers on the listener once Run is called.
func New(o Options, l net.Listener) (*Server, error) {
	t, err := template.ParseFS(web.Files, "index.html")
	if err != nil {
		return nil, fmt.Errorf("read the page: %w", err)
	}
	var page bytes.Buffer
	if err := t.Execute(&page, struct {
		config.Hub
		HasTheme, HasSettings bool
	}{o.Hub, o.Theme != "", o.Config != ""}); err != nil {
		return nil, fmt.Errorf("prepare the page: %w", err)
	}
	return &Server{Options: o, listener: l, page: page.Bytes(), uploadAge: uploadAge, id: rand.Text(), refresh: make(chan struct{}, 1), stops: map[turn]time.Time{}, reviews: map[string]bool{}}, nil
}

// Run answers requests until the context ends or the listener fails, and closes the listener.
func (s *Server) Run(ctx context.Context) error {
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { s.cleanUp(ctx) })
	if s.GitHub.Runner != nil {
		wg.Go(func() { s.followGitHub(ctx) })
		wg.Go(func() { s.followTasks(ctx) })
	}
	if s.Changes != nil {
		wg.Go(func() { s.followDiffs(ctx) })
	}
	if s.Git != nil {
		wg.Go(func() { s.followBranches(ctx) })
	}
	stopped := make(chan error, 1)
	wg.Go(func() {
		<-ctx.Done()
		limit, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
		defer cancel()
		stopped <- srv.Shutdown(limit)
	})
	err := srv.Serve(s.listener)
	cancel()
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(err, <-stopped)
}

// cleanUp deletes the images that were uploaded long ago and never sent, now and then every hour.
func (s *Server) cleanUp(ctx context.Context) {
	tick := time.NewTicker(cleanupEvery)
	defer tick.Stop()
	for {
		paths, err := s.Store.DeleteUnsentAttachments(ctx, time.Now().Add(-s.uploadAge))
		for _, path := range paths {
			err = errors.Join(err, os.Remove(path))
		}
		if err != nil && ctx.Err() == nil {
			s.Report(fmt.Errorf("delete old uploads: %w", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.page) // the browser is gone if this fails
	})
	for _, name := range []string{"style.css", "app.js", "changes.js", "commands.js", "dom.js", "form.js", "keys.js", "logic.js", "review.js", "settings.js", "view.js", "icon.svg"} {
		mux.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, web.Files, name) })
	}
	if s.Theme != "" {
		mux.HandleFunc("GET /theme.css", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			_, _ = w.Write([]byte(s.Theme)) // the browser is gone if this fails
		})
	}
	mux.HandleFunc("GET /attachments/{hub}/{id}", s.attachment)

	mux.HandleFunc("GET /api/state", s.read(s.state))
	mux.HandleFunc("GET /api/tasks/{id}", s.read(s.task))
	mux.HandleFunc("GET /api/quiet", s.read(s.quiet))
	mux.HandleFunc("GET /api/tasks/{id}/skills", s.api(s.skills))
	mux.HandleFunc("GET /api/documents/{id}", s.api(s.document))
	mux.HandleFunc("GET /api/projects", s.api(s.projects))
	mux.HandleFunc("GET /api/settings", s.api(s.settings))
	mux.HandleFunc("POST /api/attachments", s.api(s.upload))
	for path, do := range map[string]action{
		"/api/send":                  s.send,
		"/api/autopilot":             s.hubAutopilot,
		"/api/settings":              s.saveSettings,
		"/api/chat/draft":            s.chatDraft,
		"/api/chat/read":             s.markChatRead,
		"/api/questions/{id}/answer": s.answer,
		"/api/questions/{id}/hold":   s.hold,
		"/api/questions/{id}/review": s.showReview,
		"/api/documents/{id}/notes":  s.saveNotes,
		"/api/offers/{id}/send":      s.sendOffer,
		"/api/offers/{id}/dismiss":   s.dismissOffer,
		"/api/messages/{id}/resend":  s.resend,
		"/api/messages/{id}/arrived": s.arrived,
		"/api/messages/{id}/discard": s.discard,
		"/api/messages/{id}/dismiss": s.dismiss,
		"/api/messages/{id}/unblock": s.unblock,
		"/api/files/open":            s.openFile,
		"/api/github/refresh":        s.refreshGitHub,
		"/api/pulls/{id}/fix":        s.fixPull,
		"/api/pulls/{id}/draft":      func(r *http.Request) (any, error) { return s.setDraft(r, s.taskPull) },
		"/api/inbox/{id}/start":      s.startInbox,
		"/api/inbox/{id}/hide":       s.hideInbox,
		"/api/inbox/{id}/diff":       s.of(s.inboxChanges, s.openDiff),
		"/api/inbox/{id}/approve":    s.approveInbox,
		"/api/inbox/{id}/merge":      s.mergeInbox,
		"/api/inbox/{id}/draft":      func(r *http.Request) (any, error) { return s.setDraft(r, s.inboxAddress) },
		"/api/forms/{id}":            s.saveForm,
		"/api/forms/{id}/submit":     s.submitForm,
		"/api/forms/{id}/discard":    s.discardForm,
		"/api/tasks/{id}/stop":       s.stop,
		"/api/tasks/{id}/restart":    s.restart,
		"/api/tasks/{id}/close":      s.close,
		"/api/tasks/{id}/open":       s.open,
		"/api/tasks/{id}/autopilot":  s.taskAutopilot,
		"/api/tasks/{id}/follow":     s.setFollow,
		"/api/tasks/{id}/snooze":     s.snooze,
		"/api/tasks/{id}/draft":      s.draft,
		"/api/tasks/{id}/confirm":    s.confirm,
	} {
		mux.HandleFunc("POST "+path, s.api(do))
	}
	for tab, find := range map[string]func(*http.Request) (string, error){"pulls": s.taskPull, "inbox": s.inboxAddress} {
		mux.HandleFunc("GET /api/"+tab+"/{id}/pull", s.api(func(r *http.Request) (any, error) { return s.pullNow(r, find) }))
		mux.HandleFunc("POST /api/"+tab+"/{id}/dequeue", s.api(func(r *http.Request) (any, error) { return s.dequeue(r, find) }))
	}
	for tab, find := range map[string]findPull{"pulls": s.taskChanges, "inbox": s.inboxChanges} {
		changes := "/api/" + tab + "/{id}/changes"
		mux.HandleFunc("GET /api/"+tab+"/{id}/description", s.api(s.of(find, s.description)))
		mux.HandleFunc("GET "+changes, s.api(s.of(find, s.changes)))
		mux.HandleFunc("GET "+changes+"/file", s.api(s.of(find, s.changedFile)))
		mux.HandleFunc("GET "+changes+"/threads", s.api(s.of(find, s.threads)))
		mux.HandleFunc("POST "+changes+"/reply", s.api(s.of(find, s.replyThread)))
		mux.HandleFunc("POST "+changes+"/resolve", s.api(s.of(find, s.resolveThread)))
		mux.HandleFunc("POST "+changes+"/note", s.api(s.of(find, s.savePullNote)))
		mux.HandleFunc("POST "+changes+"/send", s.api(s.of(find, s.sendPullNotes)))
		mux.HandleFunc("POST "+changes+"/decide", s.api(s.of(find, s.decidePullNotes)))
	}
	return s.guard(mux)
}

// guard refuses requests that other web pages could have made. The rule of CrossOriginProtection for
// writes holds for reads too: another site must not even find out which images exist.
func (s *Server) guard(next http.Handler) http.Handler {
	origin := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set(hubHeader, s.Hub.Name)
		h.Set("Content-Security-Policy", contentPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		// also images: after a change of ports the browser must not show one of another hub
		h.Set("Cache-Control", "no-store")
		// Any port: the iPhone app of agterm forwards the page to a free port of the phone. A site that points its
		// own name at this computer still sends that name.
		if host, _, err := net.SplitHostPort(r.Host); err != nil || host != "127.0.0.1" {
			s.fail(w, status(http.StatusForbidden, "this address does not belong to the hub"))
			return
		}
		asWrite := *r
		asWrite.Method = http.MethodPost
		if origin.Check(&asWrite) != nil {
			s.fail(w, status(http.StatusForbidden, "requests from other pages are refused"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// action handles a request and returns what the answer holds as JSON, or nil.
type action func(r *http.Request) (any, error)

// api refuses a request for another hub before anything of it is read.
func (s *Server) api(do action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(hubHeader) != s.Hub.Name {
			s.fail(w, errOtherHub)
			return
		}
		limit := int64(maxJSON)
		if r.URL.Path == "/api/attachments" {
			limit = images.MaxSize
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		answer, err := do(r)
		if err != nil {
			s.fail(w, err)
			return
		}
		if answer == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, answer)
	}
}

// read answers with 304 if the page has the current answer, see isCurrent. do returns its answer with its ETag.
func (s *Server) read(do func(r *http.Request) (any, string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.api(func(r *http.Request) (any, error) {
			s.lastRead.Store(time.Now().UnixMilli())
			if known := r.Header.Get("If-None-Match"); known != "" {
				revision, err := s.Store.Revision(r.Context())
				if err != nil {
					return nil, err
				}
				if isCurrent(known, revision, time.Now()) {
					w.Header().Set("ETag", known)
					return nil, status(http.StatusNotModified, "")
				}
			}
			answer, tag, err := do(r)
			if err == nil {
				w.Header().Set("ETag", tag)
			}
			return answer, err
		})(w, r)
	}
}

// etag names an answer by the revision of the database and by the time up to which it holds without a change
// there, in Unix milliseconds, or 0 if it does not depend on the time.
func etag(revision, until int64) string { return fmt.Sprintf(`"%d-%d"`, revision, until) }

// isCurrent says whether the answer with this ETag still holds.
func isCurrent(tag string, revision int64, now time.Time) bool {
	var known, until int64
	if n, err := fmt.Sscanf(tag, `"%d-%d"`, &known, &until); err != nil || n != 2 {
		return false
	}
	return known == revision && (until == 0 || now.UnixMilli() <= until)
}

// problem is an error with the answer that the page gets.
type problem struct {
	code      int
	text      string
	question  *questionJSON // asked now, instead of the one that was answered
	notesText string        // all notes, with those that came too late, as the agent would get them
}

func (p problem) Error() string { return p.text }

func status(code int, text string) error { return problem{code: code, text: text} }

var errOtherHub = status(http.StatusMisdirectedRequest, "this is another hub, reopen the page")

// refusals are the errors whose text is meant for the user.
var refusals = map[int][]error{
	http.StatusBadRequest: {store.ErrEmptyText, store.ErrShellCommand, store.ErrOption, store.ErrNote, store.ErrNoTitle},
	http.StatusNotFound:   {store.ErrNotFound},
	http.StatusConflict: {store.ErrQuestionClosed, store.ErrOfferClosed, store.ErrNotUncertain, store.ErrStale, store.ErrNotStale,
		store.ErrResending, store.ErrNotUnfinished, store.ErrAttachment, store.ErrSendKey, store.ErrChanged, store.ErrNoOpenSession, store.ErrTaskState,
		store.ErrRunExists, store.ErrRunNotActive, store.ErrFormClosed, store.ErrNotesChanged, store.ErrAttempt},
	http.StatusUnsupportedMediaType: {images.ErrType},
}

// fail answers with an error. The text of an unexpected one can hold paths, so the page does not get it.
func (s *Server) fail(w http.ResponseWriter, err error) {
	p := problem{code: http.StatusInternalServerError, text: "the hub failed, see its log"}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &p):
	case errors.As(err, &tooLarge):
		p = problem{code: http.StatusRequestEntityTooLarge, text: fmt.Sprintf("more than %d MB", tooLarge.Limit>>20)}
	default:
		if code := refusalCode(err); code != 0 {
			p = problem{code: code, text: err.Error()}
		} else if !errors.Is(err, context.Canceled) { // the page did not wait
			s.Report(err)
		}
	}
	if p.code == http.StatusNotModified {
		w.WriteHeader(p.code)
		return
	}
	writeJSON(w, p.code, struct {
		Error     string        `json:"error"`
		Question  *questionJSON `json:"question,omitempty"`
		NotesText string        `json:"notes_text,omitempty"`
	}{p.text, p.question, p.notesText})
}

func refusalCode(err error) int {
	for code, known := range refusals {
		for _, e := range known {
			if errors.Is(err, e) {
				return code
			}
		}
	}
	return 0
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v) // the browser is gone if this fails
}
