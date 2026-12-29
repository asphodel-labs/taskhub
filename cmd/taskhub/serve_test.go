package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/engine"
	"github.com/asphodel-labs/taskhub/internal/server"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// oneWindow is an agtermctl that knows the window "work" without sessions.
type oneWindow struct{ id string }

func (w oneWindow) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	if args[0] == "tree" {
		return `{"ok":true,"result":{"tree":{"workspaces":[]}}}`, "", 0, nil
	}
	return `{"ok":true,"result":{"windows":[{"id":"` + w.id + `","name":"work","open":true}]}}`, "", 0, nil
}

// serveHome makes a home folder with the config of the hub "work" and returns the hub's data folder.
func serveHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, dir := range []string{"work", ".config/taskhub"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	text := "[hubs.work]\ntitle = 'Work'\nroot = '~/work'\nwindow = 'work'\nport = 7801\n"
	if err := os.WriteFile(filepath.Join(home, ".config/taskhub/config.toml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := store.Dir("work")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func freePort(int) (net.Listener, error) { return server.Listen(0) }

func TestServe(t *testing.T) {
	dir := serveHome(t)
	ctx, cancel := context.WithCancel(t.Context())
	addresses, done := make(chan string, 1), make(chan error, 1)
	report := func(err error) { t.Errorf("reported %v", err) }
	go func() {
		done <- serve(ctx, "work", oneWindow{"W"}, func(port int) (net.Listener, error) {
			if port != 7801 {
				t.Errorf("port = %d, want 7801", port)
			}
			l, err := freePort(port)
			if err == nil {
				addresses <- l.Addr().String()
			}
			return l, err
		}, report)
	}()
	var address string
	select {
	case address = <-addresses:
	case err := <-done:
		t.Fatalf("serve = %v", err)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/api/state", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("X-Taskhub-Hub", "work")
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Body.Close(); err != nil || res.StatusCode != http.StatusOK {
		t.Errorf("state = %d, %v", res.StatusCode, err)
	}
	if err := serve(ctx, "work", oneWindow{"W"}, freePort, report); !errors.Is(err, engine.ErrLocked) {
		t.Errorf("a second server = %v, want ErrLocked", err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve = %v", err)
	}

	if err := serve(t.Context(), "work", oneWindow{"other"}, freePort, report); !errors.Is(err, store.ErrMismatch) {
		t.Errorf("with another window = %v, want ErrMismatch", err)
	}
	taken := errors.New("port taken")
	if err := serve(t.Context(), "work", nil, func(int) (net.Listener, error) { return nil, taken }, report); !errors.Is(err, taken) {
		t.Errorf("with a taken port = %v", err)
	}
	release, err := engine.Lock(dir)
	if err != nil {
		t.Fatalf("the lock is still held: %v", err)
	}
	if err := release(); err != nil {
		t.Error(err)
	}
}

// TestServeDemo: the demo needs no config, and leaves nothing behind.
func TestServeDemo(t *testing.T) {
	home, temp := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", temp)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stdout, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- serveDemo(ctx, w, func(err error) { t.Errorf("reported %v", err) })
		_ = w.Close()
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("no address: %v, %v", err, <-done)
	}
	address, _, _ := strings.Cut(line[strings.Index(line, "http"):], " ")
	res, err := (&http.Client{Timeout: 5 * time.Second}).Get(address)
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(res.Body)
	if err := errors.Join(err, res.Body.Close()); err != nil || !strings.Contains(string(page), `data-hub="demo"`) {
		t.Errorf("page = %s, %v", page, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serveDemo = %v", err)
	}
	for _, dir := range []string{home, temp} {
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("%s has %v, %v, want nothing", dir, left, err)
		}
	}
}

func TestServeArguments(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // has no config
	for _, tt := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--hub", "work", "serve"}, 1, "read config"},
		{[]string{"--hub", "work", "serve", "x"}, 2, `unexpected argument "x"`},
		{[]string{"serve", "--demo", "x"}, 2, `unexpected argument "x"`},
	} {
		var stdout, stderr bytes.Buffer
		if code := dispatch(commands, tt.args, "", &stdout, &stderr); code != tt.code || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("%q: code = %d, stderr = %q, want %d and %q", tt.args, code, stderr.String(), tt.code, tt.want)
		}
	}
}
