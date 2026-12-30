package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/asphodel-labs/taskhub/internal/prompts"
)

// followTasks tells the agents of tasks what is new in their pull requests, until the context ends. In contrast to
// followGitHub it also does so while no page is open.
func (s *Server) followTasks(ctx context.Context) {
	tick := time.NewTicker(pullsTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := s.checkFollows(ctx, time.Now().Add(-pullsEvery)); err != nil && ctx.Err() == nil {
			s.Report(fmt.Errorf("follow pull requests: %w", err))
		}
	}
}

// checkFollows asks GitHub about the pull requests to follow that were not checked since a time.
func (s *Server) checkFollows(ctx context.Context, since time.Time) error {
	list, err := s.Store.DueFollows(ctx, since.UnixMilli())
	if err != nil || len(list) == 0 {
		return err
	}
	env, loginErr := s.GitHub.Environ(ctx)
	errs := []error{loginErr}
	for _, f := range list {
		if loginErr != nil {
			errs = append(errs, s.Store.SkipFollow(ctx, f))
			continue
		}
		activity, err := s.GitHub.Activity(ctx, env, f.URL)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f.URL, err), s.Store.SkipFollow(ctx, f))
			continue
		}
		told, err := s.Store.SaveActivity(ctx, f, activity, prompts.PullNote)
		if told {
			s.Wake()
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
