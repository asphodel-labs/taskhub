// Command demovideo serves the page of taskhub for a video. The page and the server are the real ones, but the router and
// the agents follow a script: each line on stdin is the name of its next step, and one line on stdout answers it.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/demo"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/server"
	"github.com/asphodel-labs/taskhub/internal/store"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "usage: demovideo STORY, one of: %s\n", strings.Join(demo.Stories(), ", "))
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := play(ctx, os.Args[1], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "demovideo:", err)
		os.Exit(1)
	}
}

// play serves a story until in or ctx ends.
func play(ctx context.Context, name string, in io.Reader, out io.Writer) (err error) {
	dir, err := os.MkdirTemp("", "taskhub-video-")
	if err != nil {
		return fmt.Errorf("create a folder for the story: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	hub := config.Hub{Name: "video", Title: "Demo", Root: "/projects"} // nothing is there, so a form can keep only its project
	db, err := store.Open(ctx, dir, hub.Name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := db.Bind(ctx, hub.Root, "video"); err != nil {
		return err
	}
	story, err := demo.NewStory(ctx, db, dir, hub.Root, name)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	srv, err := server.New(server.Options{Hub: hub, Store: db, DataDir: dir, Window: agterm.NewWindow(noAgterm{}, "video"),
		Wake: func() {}, Report: func(err error) { fmt.Fprintln(os.Stderr, "demovideo:", err) },
		Skills: demo.Skills, GitHub: github.Client{User: demo.User}, Changes: &demo.Changes{}}, listener)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	ctx, cancel := context.WithCancel(ctx)
	served := make(chan error, 1)
	go func() { served <- srv.Run(ctx) }()
	defer func() { cancel(); err = errors.Join(err, <-served) }()

	if _, err := fmt.Fprintf(out, "http://%s/\n", listener.Addr()); err != nil {
		return fmt.Errorf("write the address: %w", err)
	}
	lines := bufio.NewScanner(in)
	steps, ended := make(chan string), make(chan error, 1)
	go func() { // a read of stdin does not end with ctx
		for lines.Scan() {
			steps <- lines.Text()
		}
		ended <- lines.Err()
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-ended:
			return err
		case step := <-steps:
			reply := "ok"
			if err := story.Play(step); err != nil {
				reply = "error: " + strings.ReplaceAll(err.Error(), "\n", " ")
			}
			if _, err := fmt.Fprintln(out, reply); err != nil {
				return fmt.Errorf("answer a step: %w", err)
			}
		}
	}
}

// noAgterm refuses every command: the story has no sessions.
type noAgterm struct{}

func (noAgterm) Run(context.Context, string, string, ...string) (string, string, int, error) {
	return `{"ok":false,"error":"the demo has no agterm"}`, "", 1, nil
}
