package report

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/images"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	program = "'/bin/taskhub' --hub work"
	png     = "\x89PNG\r\n\x1a\nrest"
	// what a shell or a database could change
	hardText = "- it's \"done\" 👩‍💻\n\n\t$HOME `x` \\n --good; 50%\n"
)

// session is an active run with its database.
type session struct {
	*testing.T
	store *store.Store
	env   Env
}

// newSession starts a run of a new task, or of the router.
func newSession(t *testing.T, router bool) session {
	t.Helper()
	return newSessionIn(t, router, "/root")
}

func newSessionIn(t *testing.T, router bool, root string) session {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "work") // the folders next to it belong to other hubs
	db, err := store.Open(t.Context(), dir, "work")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Bind(t.Context(), root, "w1"); err != nil {
		t.Fatal(err)
	}
	s := session{T: t, store: db, env: Env{Hub: "work", DataDir: dir, Command: program, PaneID: "p", ConversationID: "c"}}
	var task int64
	if !router {
		if task, err = db.CreateTask(t.Context(), "Fix it", "/root/api"); err != nil {
			t.Fatal(err)
		}
	}
	run, err := db.StartRun(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	s.env.RunID = run.ID
	if err := errors.Join(db.SetRunSession(t.Context(), run.ID, "s", "p"), db.LaunchRun(t.Context(), run.ID, "p", root, store.Process{PID: 42}),
		db.BindRun(t.Context(), s.caller(), "/log")); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s session) caller() store.Caller {
	return store.Caller{RunID: s.env.RunID, PaneID: "p", ConversationID: "c"}
}

func (s session) run(args ...string) (string, error) {
	s.Helper()
	var out bytes.Buffer
	env := s.env
	env.Stdout = &out
	err := Run(s.Context(), args[0], args[1:], env)
	if err != nil && out.Len() > 0 {
		s.Errorf("%q failed and printed %q", args, out.String())
	}
	return out.String(), err
}

func (s session) ok(args ...string) string {
	s.Helper()
	out, err := s.run(args...)
	if err != nil {
		s.Fatalf("%q: %v", args, err)
	}
	return out
}

func (s session) refused(want string, args ...string) {
	s.Helper()
	if _, err := s.run(args...); err == nil || !strings.Contains(err.Error(), want) {
		s.Errorf("%q: %v, want %q", args, err, want)
	}
}

func (s session) task() store.Task {
	s.Helper()
	got, err := s.store.Task(s.Context(), 1)
	if err != nil {
		s.Fatal(err)
	}
	return got
}

// entries returns the task's conversation as "kind: text".
func (s session) entries() (entries []string) {
	s.Helper()
	_, messages, err := s.store.History(s.Context(), 1)
	if err != nil {
		s.Fatal(err)
	}
	for _, m := range messages {
		entries = append(entries, string(m.Kind)+": "+m.Body)
	}
	return entries
}

func (s session) wantEntries(want ...string) {
	s.Helper()
	if got := s.entries(); !reflect.DeepEqual(got, want) {
		s.Errorf("conversation = %q, want %q", got, want)
	}
}

func (s session) revision() int64 {
	s.Helper()
	revision, err := s.store.Read(s.Context(), func(*sql.Tx) error { return nil })
	if err != nil {
		s.Fatal(err)
	}
	return revision
}

func (s session) file(name, content string) string {
	s.Helper()
	path := filepath.Join(s.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		s.Fatal(err)
	}
	return path
}

func (s session) copies() int {
	s.Helper()
	files, err := filepath.Glob(filepath.Join(s.env.DataDir, images.Folder, "*"))
	if err != nil {
		s.Fatal(err)
	}
	return len(files)
}

func TestStage(t *testing.T) {
	s := newSession(t, false)
	s.ok("stage", "planning", hardText, "--left", "30")
	got := s.task()
	if got.Stage != "planning" || got.Phrase != hardText || got.LeftMin == nil || *got.LeftMin != 30 || got.LeftAt == 0 {
		t.Errorf("task = %+v", got)
	}
	s.ok("stage", "--left=0", "planning", hardText) // only a new estimate
	s.ok("stage", "waiting", "for the build")
	if got := s.task(); got.Stage != "waiting" || got.LeftMin == nil || *got.LeftMin != 0 {
		t.Errorf("task = %+v, want the last estimate kept", got)
	}
	estimates, err := s.store.Estimates(t.Context(), 1)
	if err != nil || len(estimates) != 2 || estimates[0].GivenMin != 30 || estimates[1].GivenMin != 0 {
		t.Errorf("estimates = %+v, %v, want 30 and 0", estimates, err)
	}
	s.wantEntries("stage: planning: "+hardText, "stage: waiting: for the build")
}

func TestStageUntil(t *testing.T) {
	s := newSession(t, false)
	s.ok("stage", "waiting", "for the check", "--until", "2999-01-01 09:00")
	if got, want := s.task().WaitUntil, time.Date(2999, 1, 1, 9, 0, 0, 0, time.Local).UnixMilli(); got != want {
		t.Errorf("waits until %d, want %d", got, want)
	}
	s.ok("stage", "waiting", "for the check", "--until", "2999-01-02 09:00") // only a new time
	s.ok("stage", "planning", "the next part")
	if got := s.task().WaitUntil; got != 0 {
		t.Errorf("waits until %d after another stage", got)
	}
	s.wantEntries("stage: waiting: for the check (until 2999-01-01 09:00)", "stage: waiting: for the check (until 2999-01-02 09:00)", "stage: planning: the next part")
}

func TestReviewOfPull(t *testing.T) {
	s := newSession(t, false)
	if got := s.ok("stage", "waiting", "for the build"); !strings.Contains(got, "Nothing wakes you") {
		t.Errorf("outside a review: %q", got)
	}
	db, err := sql.Open("sqlite", filepath.Join(s.env.DataDir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO follows (task_id, url, review) VALUES (1, 'https://github.com/o/r/pull/7', 1)`); err != nil {
		t.Fatal(err)
	}
	s.refused("run finish again with --review-over", "finish", "2 findings", "--good", "--no-branch")
	if got := s.ok("stage", "waiting", "for the author"); !strings.Contains(got, "something new in the pull request") {
		t.Errorf("in a review: %q", got)
	}
	if err := s.store.SetFollow(t.Context(), 1, false); err != nil {
		t.Fatal(err)
	}
	if got := s.ok("stage", "waiting", "for the author"); !strings.Contains(got, "nothing wakes you") {
		t.Errorf("without following: %q", got)
	}
	if err := s.store.SetFollow(t.Context(), 1, true); err != nil {
		t.Fatal(err)
	}
	s.ok("finish", "approved", "--good", "--no-branch", "--review-over")
	if got := s.task(); got.State != store.TaskDone {
		t.Errorf("task = %+v", got)
	}
}

func TestPlanAndFinish(t *testing.T) {
	s := newSession(t, false)
	s.ok("plan", "0", "test", hardText, "test")
	s.ok("plan", "1", "test", hardText, "test")
	before := s.revision()
	s.refused("steps are left: "+hardText+"; test", "finish", "all good", "--good", "--no-branch")
	s.refused("run `"+program+" plan`", "finish", "all good", "--bad")
	if s.revision() != before {
		t.Error("a refused finish changed the database")
	}
	s.ok("plan", "2", "test", "new", "test") // another plan, the first step stays
	s.ok("plan", "3", "test", "new", "test")
	if got := s.task(); !reflect.DeepEqual(got.Steps, []string{"test", "new", "test"}) || got.StepsDone != 3 {
		t.Errorf("task = %+v", got)
	}
	s.ok("finish", "--good", "--no-branch", hardText)
	if got := s.task(); got.State != store.TaskDone || got.Result != hardText || got.ResultKind != store.ResultGood || !got.ToCheck || got.FinishedAt == 0 {
		t.Errorf("task = %+v, want done and to check", got)
	}
	s.wantEntries("step: test", "step: new", "step: test", "result: "+hardText)
}

func TestFinishKinds(t *testing.T) {
	for _, kind := range []store.ResultKind{store.ResultGood, store.ResultBad, store.ResultAnswer} {
		s := newSession(t, false)
		s.ok("finish", "text", "--no-branch", "--"+string(kind))
		if got := s.task(); got.ResultKind != kind || !got.ToCheck {
			t.Errorf("%s: task = %+v, want it to check", kind, got)
		}
	}
}

func TestFinishDone(t *testing.T) {
	s := newSession(t, false)
	s.ok("plan", "0", "left")
	s.refused("steps are left", "finish", "merged", "--good", "--no-branch", "--done")
	s.ok("plan", "1", "left")
	if out := s.ok("finish", "merged", "--good", "--no-branch", "--done"); !strings.Contains(out, "not asked to check it") {
		t.Errorf("answer = %q", out)
	}
	if got := s.task(); got.State != store.TaskDone || got.ToCheck || !got.DoneByAgent || got.Result != "merged" {
		t.Errorf("task = %+v, want it done by the agent", got)
	}
}

// branchGit has the branches main and topic, and main lacks 2 commits of topic.
type branchGit struct{}

func (branchGit) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	line := strings.Join(args, " ")
	switch {
	case !strings.HasPrefix(line, "-C /root/api "):
		return "", "wrong folder", 128, nil
	case strings.Contains(line, "for-each-ref"):
		return "refs/heads/main \nrefs/heads/topic \n", "", 0, nil
	case strings.Contains(line, "refs/heads/topic^"):
		return "t\n", "", 0, nil
	case strings.Contains(line, "refs/heads/main^"):
		return "m\n", "", 0, nil
	case strings.Contains(line, "rev-parse"):
		return "", "", 1, nil
	case strings.Contains(line, "--count t"):
		return "2\n", "", 0, nil
	}
	return "0\n", "", 0, nil
}

func TestFinishBranch(t *testing.T) {
	s := newSession(t, false)
	s.env.Git = branchGit{}
	s.refused("say where the work is", "finish", "r", "--good")
	s.refused("--branch once", "finish", "r", "--good", "--branch", "main", "--no-branch")
	s.refused("--branch once", "finish", "r", "--good", "--branch", "main", "--branch", "topic")
	s.refused("no such branch", "finish", "r", "--good", "--branch", "typo")
	if got := s.task(); got.State != store.TaskRunning {
		t.Errorf("state = %s after refusals", got.State)
	}
	if out := s.ok("finish", "r", "--good", "--branch", "topic"); !strings.Contains(out, "lacks 2 commits of topic") || !strings.Contains(out, program+" need") {
		t.Errorf("unmerged: %q", out)
	}
	if left, err := s.store.LeftBranches(t.Context()); err != nil || len(left) != 1 || left[0].Name != "topic" || left[0].Missing != 2 {
		t.Errorf("left = %+v, %v", left, err)
	}
	if out := s.ok("finish", "r", "--good", "--branch", "main"); strings.Contains(out, "Not merged") {
		t.Errorf("merged: %q", out)
	}
	if left, err := s.store.LeftBranches(t.Context()); err != nil || len(left) != 0 {
		t.Errorf("left after the merge = %+v, %v", left, err)
	}
}

// The user can write in the terminal after the result; then no text of the hub reopens the task.
func TestReportReopensTask(t *testing.T) {
	plan := session{T: t}.file("plan.md", "# Plan")
	for name, report := range map[string][]string{
		"stage": {"stage", "planning", "more"}, "plan": {"plan", "0", "more"}, "need": {"need", "more?"}, "review": {"review", plan, "more?"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSession(t, false)
			s.ok("stage", "planning", "x", "--left", "5")
			s.ok("finish", "first", "--answer")
			s.ok(report...)
			if got := s.task(); got.State != store.TaskRunning || got.Result != "" || got.ToCheck || got.LeftMin != nil {
				t.Errorf("task = %+v, want running without a result and an estimate", got)
			}
		})
	}
	s := newSession(t, false)
	s.ok("finish", "first", "--bad")
	s.ok("finish", "second", "--good", "--no-branch")
	if got := s.task(); got.State != store.TaskDone || got.Result != "second" || got.ResultKind != store.ResultGood {
		t.Errorf("task = %+v, want the second result", got)
	}
}

func TestMoved(t *testing.T) {
	s := newSession(t, false)
	s.ok("plan", "0", "left")
	s.ok("moved", "session #4")
	if got := s.task(); got.State != store.TaskMoved || got.Result != "" {
		t.Errorf("task = %+v, want moved without a result", got)
	}
	s.wantEntries("note: Another session has taken over this work: session #4")
	s.refused("already closed", "moved", "again")

	s = newSession(t, false)
	s.ok("finish", "result", "--good", "--no-branch")
	s.refused("already closed", "moved", "x")
	if got := s.task(); got.Result != "result" {
		t.Errorf("task = %+v, want the result kept", got)
	}
}

func TestNeed(t *testing.T) {
	s := newSession(t, false)
	path := s.file("a b.png", png)
	out := s.ok("need", "--image", path, "--image="+path, "--", hardText, "Red", "Blue (Recommended) ", "--force")
	if !strings.Contains(out, "End your turn now") {
		t.Errorf("output = %q, want the next step", out)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	q, err := s.store.Question(t.Context(), 1)
	if err != nil || q.Text != hardText || q.Source != store.SourceNeed || q.Recommended == nil || *q.Recommended != 1 ||
		!reflect.DeepEqual(q.Options, []string{"Red", "Blue (Recommended)", "--force"}) {
		t.Errorf("question = %+v, %v", q, err)
	}
	m, err := s.store.Message(t.Context(), 1)
	if err != nil || m.Kind != store.KindQuestion || m.QuestionID != 1 || m.Body != hardText || m.State != store.MessageShown || len(m.Images) != 2 {
		t.Fatalf("message = %+v, %v, want the question with two images", m, err)
	}
	for _, image := range m.Images {
		data, err := os.ReadFile(image.Path)
		if err != nil || string(data) != png || image.Name != "a b.png" || image.MIME != "image/png" || filepath.Dir(image.Path) != filepath.Join(s.env.DataDir, images.Folder) {
			t.Errorf("image = %+v, %v", image, err)
		}
	}
	if m.Images[0].Path == m.Images[1].Path {
		t.Error("both images have one copy")
	}
}

func TestNeedImageTypes(t *testing.T) {
	for ending, content := range map[string]string{".jpg": "\xff\xd8\xff\xe0", ".gif": "GIF89a", ".webp": "RIFF\x00\x00\x00\x00WEBPVP8 "} {
		s := newSession(t, false)
		s.ok("need", "q", "--image", s.file("picture", content))
		if m, err := s.store.Message(t.Context(), 1); err != nil || len(m.Images) != 1 || filepath.Ext(m.Images[0].Path) != ending {
			t.Errorf("%s: message = %+v, %v", ending, m, err)
		}
	}
}

func TestRefusesFileOfOtherHub(t *testing.T) {
	s := newSession(t, false)
	hubs := filepath.Dir(s.env.DataDir)
	elsewhere, project := t.TempDir(), t.TempDir()
	for _, dir := range []string{filepath.Join(hubs, "personal", images.Folder), filepath.Join(elsewhere, images.Folder), filepath.Join(s.env.DataDir, images.Folder)} {
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "a.png"), []byte(png), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	foreign := filepath.Join(hubs, "personal", images.Folder, "a.png")
	if err := errors.Join(
		os.Symlink(foreign, filepath.Join(project, "file.png")),
		os.Symlink(filepath.Join(hubs, "personal"), filepath.Join(project, "folder")),
		os.Symlink(elsewhere, filepath.Join(hubs, "linked")), // a hub whose data folder is on another disk
		os.Symlink("/nope", filepath.Join(hubs, "broken")),
	); err != nil {
		t.Fatal(err)
	}
	before := s.revision()
	for _, path := range []string{foreign, filepath.Join(project, "file.png"), filepath.Join(project, "folder", images.Folder, "a.png"),
		filepath.Join(elsewhere, images.Folder, "a.png")} {
		s.refused("belongs to another hub", "need", "q", "--image", path)
		s.refused("belongs to another hub", "review", path, "q")
	}
	if s.revision() != before || s.copies() != 1 {
		t.Errorf("a refused command left a change or %d images, want 1", s.copies())
	}
	s.ok("need", "q", "--image", filepath.Join(s.env.DataDir, images.Folder, "a.png")) // its own hub's
}

func TestReview(t *testing.T) {
	s := newSession(t, false)
	path := s.file("plan.md", "# Plan\r\n\n"+hardText)
	out := s.ok("review", path, hardText, "Approve", "Change it (Recommended) ")
	if !strings.Contains(out, "End your turn now") {
		t.Errorf("output = %q, want the next step", out)
	}
	name, err := filepath.EvalSymlinks(path)
	if err := errors.Join(err, os.Remove(path)); err != nil {
		t.Fatal(err)
	}
	q, err := s.store.Question(t.Context(), 1)
	if err != nil || q.Text != hardText || q.Source != store.SourceNeed || q.Recommended == nil || *q.Recommended != 1 ||
		!reflect.DeepEqual(q.Options, []string{"Approve", "Change it (Recommended)"}) {
		t.Errorf("question = %+v, %v", q, err)
	}
	want := store.Document{Name: name, Kind: store.DocumentMarkdown, Body: "# Plan\r\n\n" + hardText, Notes: []store.Note{}}
	if d, err := s.store.Document(t.Context(), 1); err != nil || !reflect.DeepEqual(d, want) {
		t.Errorf("document = %+v, %v, want %+v", d, err, want)
	}
	s.ok("review", s.file("largest.txt", strings.Repeat("a", maxDocument)), "q")
}

func TestReviewAt(t *testing.T) {
	s := newSession(t, false)
	s.ok("review", s.file("plan.md", "a\nb\nc\n"), "q", "Approve", "--at", "2-3: Which?\n- one\n- two\n\nPick:\n- Yes: all (Recommended)\n- No\n", "--at", " 1:What name?")
	first := 0
	want := []store.DocumentQuestion{
		{From: 2, To: 3, Text: "Which?\n- one\n- two\n\nPick:", Options: []string{"Yes: all (Recommended)", "No"}, Recommended: &first},
		{From: 1, To: 1, Text: "What name?", Options: []string{}},
	}
	got, err := s.store.Document(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Questions, want) {
		t.Errorf("questions = %+v, want %+v", got.Questions, want)
	}
}

func TestReviewKinds(t *testing.T) {
	s := newSession(t, false)
	for i, tt := range []struct {
		name string
		want store.DocumentKind
	}{
		{"a.md", store.DocumentMarkdown}, {"a.markdown", store.DocumentMarkdown}, {"README.MD", store.DocumentMarkdown},
		{"a.diff", store.DocumentDiff}, {"a.patch", store.DocumentDiff},
		{"a.txt", store.DocumentText}, {"main.go", store.DocumentText}, {"LICENSE", store.DocumentText},
	} {
		s.ok("review", s.file(tt.name, "x"), "q")
		if d, err := s.store.Document(t.Context(), int64(i+1)); err != nil || d.Kind != tt.want {
			t.Errorf("%s: kind = %q, %v, want %q", tt.name, d.Kind, err, tt.want)
		}
	}
}

func TestDocumentName(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, link := filepath.Join(base, "api"), filepath.Join(base, "link")
	other := filepath.Join(base, "api-old", "plan.md")
	if err := errors.Join(os.MkdirAll(filepath.Join(project, "docs"), 0o700), os.Mkdir(filepath.Dir(other), 0o700),
		os.Symlink(project, link), os.WriteFile(other, []byte("x"), 0o600), os.Symlink(other, filepath.Join(project, "linked.md"))); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	for _, tt := range []struct{ name, project, path, want string }{
		{"in the project", project, filepath.Join(project, "docs", "plan.md"), "docs/plan.md"},
		{"relative path", project, "docs/../docs/plan.md", "docs/plan.md"},
		{"project behind a symlink", link, filepath.Join(project, "docs", "plan.md"), "docs/plan.md"},
		{"path behind a symlink", project, filepath.Join(link, "docs", "plan.md"), "docs/plan.md"},
		{"file is a symlink", project, filepath.Join(project, "linked.md"), "linked.md"},
		{"name starts with dots", project, filepath.Join(project, "..plan.md"), "..plan.md"},
		{"folder next to the project", project, other, other},
		{"relative path to the outside", project, "../api-old/plan.md", other},
	} {
		if got, err := documentName(tt.project, tt.path); err != nil || got != tt.want {
			t.Errorf("%s: name = %q, %v, want %q", tt.name, got, err, tt.want)
		}
	}
}

// The name is the one of the file that is read, also if ".." follows a symlink in the path or in the current folder.
func TestDocumentBehindSymlink(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, other, data := filepath.Join(base, "api"), filepath.Join(base, "shared", "plan.md"), filepath.Join(base, "hubs", "work")
	component := filepath.Join(project, "component")
	if err := errors.Join(os.Mkdir(project, 0o700), os.MkdirAll(data, 0o700), os.MkdirAll(filepath.Join(base, "shared", "pkg"), 0o700),
		os.Symlink(filepath.Join(base, "shared", "pkg"), component), os.WriteFile(other, []byte("shared"), 0o600),
		os.WriteFile(filepath.Join(project, "plan.md"), []byte("own"), 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ dir, path, name, body string }{
		{project, "component/../plan.md", other, "shared"},
		{project, component + "/../plan.md", other, "shared"},
		{component, "../plan.md", other, "shared"},
		{project, "plan.md", "plan.md", "own"},
	} {
		t.Chdir(tt.dir)
		if d, err := readDocument(data, project, tt.path); err != nil || d.Name != tt.name || d.Body != tt.body {
			t.Errorf("%s in %s = %q with %q, %v, want %q with %q", tt.path, tt.dir, d.Name, d.Body, err, tt.name, tt.body)
		}
	}
}

func TestEndClosesNeed(t *testing.T) {
	for _, end := range [][]string{{"finish", "r", "--good", "--no-branch"}, {"moved", "x"}} {
		s := newSession(t, false)
		s.ok("need", "q", "a")
		s.ok(end...)
		if q, err := s.store.Question(t.Context(), 1); err != nil || q.State != store.QuestionClosed || q.ResolvedAt == 0 {
			t.Errorf("%s: question = %+v, %v, want closed", end[0], q, err)
		}
		if err := s.store.Answer(t.Context(), 1, store.AuthorUser, "a"); !errors.Is(err, store.ErrQuestionClosed) {
			t.Errorf("%s: answer: %v, want ErrQuestionClosed", end[0], err)
		}
	}
}

func TestHistory(t *testing.T) {
	s := newSession(t, false)
	image, err := s.store.AddAttachment(t.Context(), "a.png", "image/png", "/data/a.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.SendText(t.Context(), "", 1, "fix\nthis", []int64{image}); err != nil {
		t.Fatal(err)
	}
	d, err := s.store.ClaimPaste(t.Context(), s.env.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.store.MarkUncertain(t.Context(), d.ID), s.store.Arrived(t.Context(), d.MessageID, d.ID)); err != nil {
		t.Fatal(err)
	}
	s.ok("plan", "1", "look", "fix")
	s.ok("stage", "planning", "phrase")
	s.ok("need", "Which?", "Red")
	if err := s.store.Answer(t.Context(), 1, store.AuthorUser, "Red"); err != nil { // waits, so the agent must not see it yet
		t.Fatal(err)
	}
	document := s.file("plan.md", "a")
	s.ok("review", document, "Right?")
	if document, err = filepath.EvalSymlinks(document); err != nil {
		t.Fatal(err)
	}
	got := s.ok("history")
	got = regexp.MustCompile(`\[\d{4}-\d\d-\d\d \d\d:\d\d\]`).ReplaceAllString(got, "[T]")
	want := `Task #1: Fix it
Project: /root/api
State: running, planning: phrase
Step 1 (done): look
Step 2 (to do): fix

[T] the user:
  fix
  this
  image: /data/a.png

[T] the task's agent, step:
  look

[T] the task's agent, stage:
  planning: phrase

[T] the task's agent, question:
  Which?

[T] the task's agent, question:
  Right?
  document: ` + document + "\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	s.refused("takes no argument", "history", "1")
}

// An agent that reads an approval in the history would act on it before, or without, the checks for
// sending it.
func TestHistoryHidesUnprovenTexts(t *testing.T) {
	s := newSession(t, false)
	ctx := t.Context()
	image, err := s.store.AddAttachment(ctx, "a.png", "image/png", "/data/a.png")
	if err != nil {
		t.Fatal(err)
	}
	hidden := func(when string) {
		t.Helper()
		if got := s.ok("history"); strings.Contains(got, "push it") || strings.Contains(got, "/data/a.png") {
			t.Errorf("%s: history shows the text:\n%s", when, got)
		}
	}
	paste := func() store.Delivery {
		t.Helper()
		hidden("waiting")
		d, err := s.store.ClaimPaste(ctx, s.env.RunID)
		if err != nil {
			t.Fatal(err)
		}
		hidden("before the paste")
		if err := s.store.AdvancePaste(ctx, d.ID, store.PhasePasted); err != nil {
			t.Fatal(err)
		}
		hidden("before Return")
		return d
	}

	if _, err := s.store.SendText(ctx, "", 1, "push it", []int64{image}); err != nil {
		t.Fatal(err)
	}
	d := paste()
	if err := s.store.MarkUncertain(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	hidden("without proof")
	if err := s.store.Arrived(ctx, d.MessageID, d.ID); err != nil {
		t.Fatal(err)
	}
	if got := s.ok("history"); !strings.Contains(got, "push it") || !strings.Contains(got, "/data/a.png") {
		t.Errorf("history without the text that arrived:\n%s", got)
	}

	for _, end := range [][]string{{"need", "Which branch?"}, {"finish", "r", "--good", "--no-branch"}} {
		s := newSession(t, false)
		s.ok("need", "May I?", "Yes, push it")
		if err := s.store.Answer(ctx, 1, store.AuthorUser, "Yes, push it"); err != nil {
			t.Fatal(err)
		}
		d, err := s.store.ClaimPaste(ctx, s.env.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.AdvancePaste(ctx, d.ID, store.PhasePasted); err != nil {
			t.Fatal(err)
		}
		s.ok(end...)
		if err := s.store.AdvancePaste(ctx, d.ID, store.PhaseReturnPending); !errors.Is(err, store.ErrStale) {
			t.Fatalf("Return after %s: %v, want ErrStale", end[0], err)
		}
		if got := s.ok("history"); strings.Contains(got, "push it") {
			t.Errorf("history after %s shows the refused approval:\n%s", end[0], got)
		}
	}
}

func TestRouterSession(t *testing.T) {
	s := newSession(t, true)
	if _, err := s.store.CreateTask(t.Context(), "Other", "/root/api"); err != nil {
		t.Fatal(err)
	}
	if got := s.ok("history", "1"); !strings.HasPrefix(got, "Task #1: Other") {
		t.Errorf("history = %q", got)
	}
	s.refused("something is missing", "history")
	s.refused("not found", "history", "7")
	s.refused("not the number of a task", "history", "x")
	for _, args := range [][]string{{"stage", "planning", "x"}, {"plan", "0", "x"}, {"need", "q"}, {"review", "x", "q"}, {"finish", "r", "--good", "--no-branch"}, {"moved", "x"}} {
		s.refused("Only the agent of a task", args...)
	}
}

func TestReply(t *testing.T) {
	s := newSession(t, false)
	db, err := sql.Open("sqlite", filepath.Join(s.env.DataDir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO questions (id, task_id, run_id, source, text, opened_at)
		VALUES (5, 1, ?, 'router', 'q', 1)`, s.env.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.AddMessage(t.Context(), store.Message{TaskID: 1, Recipient: store.ToTask, Author: store.AuthorRouter,
		Kind: store.KindQuestion, Body: "q", QuestionID: 5, State: store.MessageQueued}); err != nil {
		t.Fatal(err)
	}
	s.refused("not sent to you yet", "reply", "5", hardText)
	if _, err := s.store.ClaimWake(t.Context(), s.caller(), func(m store.Message, _ string) (string, bool) { return m.Body, true }); err != nil {
		t.Fatal(err)
	}
	s.ok("reply", "5", hardText)
	s.wantEntries("question: q") // the reply has not reached the router yet
	if m, err := s.store.Message(t.Context(), 2); err != nil || m.Recipient != store.ToRouter || m.State != store.MessageQueued || m.QuestionID != 5 {
		t.Errorf("message = %+v, %v, want a text for the router", m, err)
	}
	s.refused("has an answer already", "reply", "5", "again")
}

func TestReplyRefused(t *testing.T) {
	s := newSession(t, false)
	s.ok("need", "q") // a question to the user is not one of the router
	for _, number := range []string{"1", "9"} {
		s.refused("Check the number", "reply", number, "text")
	}
	s.refused("not the number of a question", "reply", "x", "text")
}

func TestRefusedArguments(t *testing.T) {
	s := newSession(t, false)
	before := s.revision()
	big := s.file("big.png", png)
	if err := os.Truncate(big, images.MaxSize+1); err != nil {
		t.Fatal(err)
	}
	image := s.file("a.png", png)
	plan := s.file("plan.md", "# Plan")
	for _, tt := range []struct {
		want string
		args []string
	}{
		{"use analyzing, planning, implementing, reviewing, finalizing, waiting", []string{"stage", "coding", "x"}},
		{"usage: " + program + " stage STAGE", []string{"stage", "planning"}},
		{`first "the": put each whole text in single quotes`, []string{"stage", "planning", "read", "the", "code"}},
		{"whole number of minutes", []string{"stage", "planning", "x", "--left", "10m"}},
		{"not a local time such as", []string{"stage", "waiting", "x", "--until", "tomorrow"}},
		{"is over: it is", []string{"stage", "waiting", "x", "--until", "2020-01-01 09:00"}},
		{"only with the stage waiting", []string{"stage", "planning", "x", "--until", "2999-01-01 09:00"}},
		{"whole number of minutes", []string{"stage", "planning", "x", "--left=-1"}},
		{"--left needs a value", []string{"stage", "planning", "x", "--left"}},
		{"--good is not a flag", []string{"stage", "planning", "x", "--good"}},
		{"texts is empty", []string{"stage", "planning", " \n"}},
		{"not the number of finished steps", []string{"plan", "read", "write"}},
		{"3 finished steps, but the plan has 2", []string{"plan", "3", "a", "b"}},
		{"put -- before the texts", []string{"plan", "0", "a", "--left", "5"}},
		{"exactly one of", []string{"finish", "r"}},
		{"exactly one of", []string{"finish", "r", "--good", "--bad"}},
		{"takes no value", []string{"finish", "--good=r"}},
		{"mark at most one", []string{"need", "q", "a (Recommended)", "b (Recommended)"}},
		{"start it with a word", []string{"need", "q", "!ls"}},
		{"start it with a word", []string{"need", "q", "\n !ls"}},
		{"start it with a word", []string{"need", "q", "/clear (Recommended)"}},
		{"the text is empty", []string{"need", "q", "(Recommended)"}},
		{"not a png, jpg, gif or webp", []string{"need", "q", "--image", image, "--image", s.file("x.png", "<svg/>")}},
		{"larger than 20 MB", []string{"need", "q", "--image", big}},
		{"not a file", []string{"need", "q", "--image", t.TempDir()}},
		{"no such file", []string{"need", "q", "--image", "/nope.png"}},
		{"usage: " + program + " review FILE", []string{"review", plan}},
		{"--image is not a flag", []string{"review", plan, "q", "--image", image}},
		{"mark at most one", []string{"review", plan, "q", "a (Recommended)", "b (Recommended)"}},
		{"start it with a word", []string{"review", plan, "q", "!ls"}},
		{"start it with a word", []string{"review", plan, "q", "--at", "1: q\n- !ls"}},
		{"does not start with the lines", []string{"review", plan, "q", "--at", "what?"}},
		{"the file has the lines 1-", []string{"review", plan, "q", "--at", "0: q"}},
		{"the file has the lines 1-", []string{"review", plan, "q", "--at", "2-1: q"}},
		{"the file has the lines 1-", []string{"review", plan, "q", "--at", "1-9999: q"}},
		{"has no question", []string{"review", plan, "q", "--at", "1:\n- Yes"}},
		{"mark at most one", []string{"review", plan, "q", "--at", "1: q\n- a (Recommended)\n- b (Recommended)"}},
		{"has no recommended answer", []string{"review", plan, "q", "a (Recommended)", "--at", "1: q\n- Yes"}},
		{"start it with a word", []string{"review", plan, "q", "/clear"}},
		{"no such file", []string{"review", "/nope.md", "q"}},
		{"not a file", []string{"review", t.TempDir(), "q"}},
		{"the file is empty", []string{"review", s.file("empty.md", ""), "q"}},
		{"the file is empty", []string{"review", s.file("blank.md", " \n\n"), "q"}},
		{"larger than 512 KB", []string{"review", s.file("big.md", strings.Repeat("a", maxDocument+1)), "q"}},
		{"not a text in UTF-8", []string{"review", s.file("latin.md", "caf\xe9"), "q"}},
		{"not a text in UTF-8", []string{"review", s.file("nul.md", "a\x00b"), "q"}},
	} {
		t.Run(fmt.Sprint(tt.args), func(t *testing.T) {
			s := s
			s.T = t
			s.refused(tt.want, tt.args...)
		})
	}
	if s.revision() != before || s.copies() != 0 {
		t.Errorf("a refused command left a change or %d images", s.copies())
	}
}

func TestForeignSession(t *testing.T) {
	s := newSession(t, false)
	other := newSession(t, false) // another hub's database
	ended := newSession(t, false)
	if err := claudelog.End(t.Context(), ended.store, store.Run{ID: ended.env.RunID}, ""); err != nil {
		t.Fatal(err)
	}
	image := s.file("a.png", png)
	for _, tt := range []struct {
		name, want string
		s          session
		change     func(*Env)
	}{
		{"not from taskhub", "TASKHUB_RUN is not set", s, func(e *Env) { e.RunID = "" }},
		{"run of another hub", `hub "work": run "` + other.env.RunID, s, func(e *Env) { e.RunID = other.env.RunID }},
		{"ended run", "do not try again", ended, func(*Env) {}},
		{"other pane", "wrong pane", s, func(e *Env) { e.PaneID = "x" }},
		{"other conversation", "wrong conversation", s, func(e *Env) { e.ConversationID = "x" }},
		{"no database", "find the hub's database", s, func(e *Env) { e.DataDir = filepath.Join(e.DataDir, "nope") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.s
			s.T = t
			before := s.revision()
			tt.change(&s.env)
			for _, args := range [][]string{{"stage", "planning", "x"}, {"plan", "0", "x"}, {"need", "q", "--image", image}, {"review", image, "q"},
				{"finish", "r", "--good", "--no-branch"}, {"moved", "x"}, {"reply", "1", "x"}, {"history"}} {
				s.refused(tt.want, args...)
			}
			if s.revision() != before || s.copies() != 0 {
				t.Error("a refused command left a change")
			}
		})
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("broken") }

func TestOutputFails(t *testing.T) {
	s := newSession(t, false)
	s.env.Stdout = brokenWriter{}
	if err := Run(t.Context(), "history", nil, s.env); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("err = %v, want the write error", err)
	}
}

func TestPR(t *testing.T) {
	s := newSession(t, false)
	s.refused("not the address of a pull request", "pr", "https://example.com/o/r/pull/7")
	s.refused("something is missing", "pr")
	if out := s.ok("pr", "https://github.com/o/r/pull/7/files"); !strings.Contains(out, "Saved") {
		t.Errorf("answer = %q", out)
	}
	pulls, err := s.store.DuePulls(t.Context(), 0)
	if err != nil || len(pulls) != 1 || pulls[0].URL != "https://github.com/o/r/pull/7" || pulls[0].TaskID != 1 {
		t.Errorf("pulls = %+v, %v", pulls, err)
	}
	newSession(t, true).refused("Only the agent of a task", "pr", "https://github.com/o/r/pull/7")
}

// worktreeGit has one linked worktree.
type worktreeGit struct {
	path string
	at   int64
}

func (g worktreeGit) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	if slices.Contains(args, "worktree") {
		return "worktree /p\nHEAD a\n\nworktree " + g.path + "\nHEAD a\n\n", "", 0, nil
	}
	return fmt.Sprintf("a HEAD@{%d} \n", g.at), "", 0, nil
}

func TestWorktree(t *testing.T) {
	s := newSession(t, false)
	dir := t.TempDir()
	at := time.Now().Unix()
	s.env.Git = worktreeGit{dir, at - 60}
	s.refused("older than your task", "worktree", dir)
	s.env.Git = worktreeGit{dir, at}
	s.refused("is not the folder of a worktree", "worktree", t.TempDir())
	if out := s.ok("worktree", dir+"/"); !strings.Contains(out, "Saved") {
		t.Errorf("answer = %q", out)
	}
	s.ok("finish", "ok", "--good", "--no-branch")
	err := errors.Join(s.store.Confirm(t.Context(), 1, s.task().FinishedAt), s.store.EndRun(t.Context(), s.env.RunID, "", store.LogRead{Path: "/log"}))
	list, listErr := s.store.UnneededWorktrees(t.Context())
	if err != nil || listErr != nil || len(list) != 1 || list[0].Path != dir || list[0].MadeAt != at {
		t.Errorf("worktrees = %+v, %v, %v", list, err, listErr)
	}
	newSession(t, true).refused("Only the agent of a task", "worktree", dir)
}

func TestPropose(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"api", "web"} {
		if err := os.MkdirAll(filepath.Join(root, name, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "config.toml")
	text := fmt.Sprintf("[hubs.work]\ntitle = \"Work\"\nroot = %q\nwindow = \"work\"\nport = 7801\ngithub_user = \"me\"\n", root)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	hub := cfg.Hubs["work"]
	s := newSessionIn(t, false, root)
	s.env.Config = func() (config.Hub, error) { return hub, nil }
	s.refused("Its projects: api, web", "propose", "shop", "Dark mode", "Do it")
	s.refused("something is missing", "propose", "web", "Dark mode")
	s.refused("at most 200", "propose", "web", strings.Repeat("ä", 201), "Do it")
	for _, project := range []string{"web", filepath.Join(root, "web")} {
		if out := s.ok("propose", project, " Dark\nmode ", hardText); !strings.Contains(out, "waits for the user") {
			t.Errorf("answer = %q", out)
		}
	}
	forms, err := s.store.Forms(t.Context())
	if err != nil || len(forms) != 2 {
		t.Fatalf("forms = %+v, %v, want two", forms, err)
	}
	for _, f := range forms {
		if f.From != 1 || f.ProjectPath != filepath.Join(root, "web") || f.Title != "Dark mode" || f.Description != hardText {
			t.Errorf("form = %+v", f)
		}
	}
	if out := s.ok("history"); !strings.Contains(out, "Proposed a new task for web: Dark mode") {
		t.Errorf("history = %q", out)
	}

	router := newSessionIn(t, true, root)
	router.env.Config = s.env.Config
	router.refused("Only the agent of a task", "propose", "web", "Dark mode", "Do it")
	hub.Root = "/other"
	s.refused("does not match", "propose", "web", "Dark mode", "Do it")
}
