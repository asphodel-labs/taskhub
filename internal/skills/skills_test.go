package skills

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/execx"
)

// claude answers one call.
type claude struct {
	stdout, stderr string
	code           int
	err            error

	stdin, call, dir string
	env              map[string]string
}

func (c *claude) Run(ctx context.Context, stdin, name string, args ...string) (string, string, int, error) {
	c.stdin, c.call, c.dir, c.env = stdin, name+" "+strings.Join(args, " "), execx.Dir(ctx), execx.Env(ctx)
	return c.stdout, c.stderr, c.code, c.err
}

func TestList(t *testing.T) {
	c := &claude{stdout: `{"type":"system","subtype":"init"}
{"type":"control_response","response":{"subtype":"success","request_id":"skills","response":{"commands":[` +
		`{"name":"deploy","description":" Deploys it (project)\n","argumentHint":"[target]"},` +
		`{"name":"compact","description":"Free up context","argumentHint":"","builtin":true},` +
		`{"name":"review:pr","description":"(review) Reviews","argumentHint":""}]}}}
`}
	env := map[string]string{"CLAUDE_CONFIG_DIR": "/c"}
	got, err := Client{Runner: c, Command: []string{"claude", "--model", "opus"}, Env: env}.List(t.Context(), "/projects/web")
	want := []Skill{{Name: "deploy", Description: "Deploys it (project)", Hint: "[target]"}, {Name: "review:pr", Description: "(review) Reviews"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("List = %+v, %v, want %+v", got, err, want)
	}
	if c.dir != "/projects/web" || !reflect.DeepEqual(c.env, env) || !strings.Contains(c.stdin, `"initialize"`) {
		t.Errorf("called in %q with %v and %q", c.dir, c.env, c.stdin)
	}
	if !strings.HasPrefix(c.call, "claude --model opus --print ") || !strings.Contains(c.call, `{"disableAllHooks":true}`) {
		t.Errorf("call = %s", c.call)
	}
}

func TestListFails(t *testing.T) {
	for want, c := range map[string]*claude{
		"no such program":         {code: -1, err: errors.New("no such program")},
		"ended with 1: no login":  {code: 1, stderr: "no login\n"},
		"gave no answer":          {stdout: "{\"type\":\"system\"}\nnot JSON\n"},
		"skills: not initialized": {stdout: `{"type":"control_response","response":{"subtype":"error","error":"not initialized"}}`},
	} {
		if got, err := (Client{Runner: c, Command: []string{"claude"}}).List(t.Context(), "/p"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("List = %v, %v, want an error with %q", got, err, want)
		}
	}
}
