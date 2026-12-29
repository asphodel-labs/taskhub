package server

import (
	"fmt"
	"net/http"
)

// skills returns the skills that the agent of a task can use.
func (s *Server) skills(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	task, err := s.Store.Task(r.Context(), id)
	if err != nil {
		return nil, err
	}
	list, err := s.Skills(r.Context(), task.ProjectPath)
	if err != nil {
		if r.Context().Err() == nil { // the page still waits
			s.Report(fmt.Errorf("task %d: %w", id, err))
		}
		return nil, status(http.StatusBadGateway, "Claude Code did not list them, see the log of the hub")
	}
	return list, nil
}
