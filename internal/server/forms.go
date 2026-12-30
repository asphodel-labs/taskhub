package server

import (
	"net/http"
	"slices"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// formFields is what the user can change in the form of a new task.
type formFields struct {
	Project     string `json:"project"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Brainstorm  bool   `json:"brainstorm"`
	Plan        bool   `json:"plan"`
	PeerChat    bool   `json:"peer_chat"`
	PeerReview  bool   `json:"peer_review"` // the final review
}

type formJSON struct {
	ID        int64       `json:"id"`
	From      int64       `json:"from"` // the task whose agent proposed it, or 0
	CreatedAt int64       `json:"created_at"`
	Images    []imageJSON `json:"images"`
	formFields
}

func (s *Server) formsJSON(forms []store.Form) []formJSON {
	out := []formJSON{}
	for _, f := range forms {
		form := formJSON{ID: f.ID, From: f.From, CreatedAt: f.CreatedAt, Images: []imageJSON{}, formFields: formFields{Project: s.project(f.ProjectPath), Title: f.Title,
			Description: f.Description, Brainstorm: f.Brainstorm, Plan: f.Plan, PeerChat: f.PeerChat, PeerReview: f.PeerReview}}
		for _, image := range f.Images {
			form.Images = append(form.Images, s.imageJSON(image.ID, image.Name))
		}
		out = append(out, form)
	}
	return out
}

// projects returns the names of the hub's projects.
func (s *Server) projects(*http.Request) (any, error) {
	projects, err := s.Hub.Projects()
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, p := range projects {
		names = append(names, s.project(p.Path))
	}
	return names, nil
}

// projectPath returns the path of a project by its name. The one that the form has already needs no search.
func (s *Server) projectPath(r *http.Request, form int64, name string) (string, error) {
	forms, err := s.Store.Forms(r.Context())
	if err != nil {
		return "", err
	}
	if i := slices.IndexFunc(forms, func(f store.Form) bool { return f.ID == form }); i >= 0 && s.project(forms[i].ProjectPath) == name {
		return forms[i].ProjectPath, nil
	}
	projects, err := s.Hub.Projects()
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(projects, func(p config.Project) bool { return s.project(p.Path) == name })
	if i < 0 {
		return "", status(http.StatusBadRequest, "choose a project of this hub")
	}
	return projects[i].Path, nil
}

// formInput reads the fields of a form.
func (s *Server) formInput(r *http.Request) (id int64, in store.FormInput, err error) {
	var fields formFields
	if id, err = decodeFor(r, &fields); err != nil {
		return 0, in, err
	}
	path, err := s.projectPath(r, id, fields.Project)
	if err != nil {
		return 0, in, err
	}
	return id, store.FormInput{ProjectPath: path, Title: fields.Title, Description: fields.Description,
		Brainstorm: fields.Brainstorm, Plan: fields.Plan, PeerChat: fields.PeerChat, PeerReview: fields.PeerReview}, nil
}

func (s *Server) saveForm(r *http.Request) (any, error) {
	id, in, err := s.formInput(r)
	if err != nil {
		return nil, err
	}
	return nil, s.Store.SaveForm(r.Context(), id, in)
}

func (s *Server) submitForm(r *http.Request) (any, error) {
	id, in, err := s.formInput(r)
	if err != nil {
		return nil, err
	}
	task, err := s.Store.SubmitForm(r.Context(), id, in, prompts.NewTask(in, s.Hub))
	if err := s.wakeAfter(err); err != nil {
		return nil, err
	}
	return map[string]int64{"task": task}, nil
}

func (s *Server) discardForm(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.Store.DiscardForm(r.Context(), id)
}
