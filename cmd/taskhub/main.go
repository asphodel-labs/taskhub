// Command taskhub runs task hubs for coding agents inside agterm.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/config"
)

const (
	hubEnv = "TASKHUB_HUB"
	usage  = "usage: taskhub [--hub NAME] COMMAND [ARGUMENT ...]"
	help   = usage + `

--hub NAME or ` + hubEnv + `=NAME chooses the hub. The commands for you:

` + upHelp + downHelp + statusHelp + startReviewHelp + serveHelp + `
The agents get their own commands from taskhub.`

	upHelp = `  up            start a hub, or what is missing of it, and open its page
  up --all      start all hubs of the config
  up --rebind   start a hub that has another root or window than before
`
	downHelp = `  down          stop the server of a hub; its agents keep running
`
	statusHelp = `  status        show all hubs: running or not, and which one needs you
`
	startReviewHelp = `  start-review LINK  start the review of a pull request on GitHub, if its repository is a project of the hub
`
	serveHelp = `  serve --demo  show the page with sample data, without config, agterm or Claude
`

	exitError = 1
	exitUsage = 2
)

// invocation is what a subcommand gets to work with.
type invocation struct {
	hub            string          // empty only for the commands that run without a hub
	flags          map[string]bool // the values of command.flags
	args           []string        // what follows the flags
	stdout, stderr io.Writer
}

// command is one subcommand.
type command struct {
	// help is what --help shows for a command that a user calls. For the others all arguments go to run.
	help string
	// flags are the boolean flags that dispatch parses.
	flags []string
	// noHub reports whether the command runs without a hub with these flag values; nil means never.
	noHub func(flags map[string]bool) bool
	// run does the work and returns the exit code.
	run func(invocation) int
}

var commands = map[string]command{
	// user
	"up":     {help: "usage: taskhub --hub NAME up [--rebind], or taskhub up --all\n\n" + upHelp, flags: []string{"all", "rebind"}, noHub: func(f map[string]bool) bool { return f["all"] }, run: runUp},
	"down":   {help: "usage: taskhub --hub NAME down\n\n" + downHelp, run: runDown},
	"status": {help: "usage: taskhub status\n\n" + statusHelp, noHub: func(map[string]bool) bool { return true }, run: runStatus},

	"start-review": {help: "usage: taskhub --hub NAME start-review LINK\n\n" + startReviewHelp, run: runStartReview},

	// task agent
	"stage":       {run: runReport("stage")},
	"plan":        {run: runReport("plan")},
	"need":        {run: runReport("need")},
	"review":      {run: runReport("review")},
	"review-code": {run: runReport("review-code")},
	"finish":      {run: runReport("finish")},
	"moved":       {run: runReport("moved")},
	"reply":       {run: runReport("reply")},
	"pr":          {run: runReport("pr")},
	"worktree":    {run: runReport("worktree")},
	"propose":     {run: runReport("propose")},
	"history":     {run: runReport("history")}, // also the router's

	// router
	"tasks":    {run: runRoute("tasks")},
	"projects": {run: runRoute("projects")},
	"show":     {run: runRoute("show")},
	"start":    {run: runRoute("start")},
	"forward":  {run: runRoute("forward")},
	"offer":    {run: runRoute("offer")},
	"answer":   {run: runRoute("answer")},
	"say":      {run: runRoute("say")},
	"ask":      {run: runRoute("ask")},
	"done":     {run: runRoute("done")},
	"settle":   {run: runRoute("settle")},

	// internal
	"hook":   {run: runHook},
	"serve":  {help: "usage: taskhub serve --demo\n\n" + serveHelp, flags: []string{"demo"}, noHub: func(f map[string]bool) bool { return f["demo"] }, run: runServe},
	"launch": {run: runLaunch},
}

func main() {
	os.Exit(dispatch(commands, os.Args[1:], os.Getenv(hubEnv), os.Stdout, os.Stderr))
}

// dispatch finds the hub and the subcommand, runs it and returns the exit code.
func dispatch(cmds map[string]command, args []string, envHub string, stdout, stderr io.Writer) int {
	// a failed write to stderr has no other place to go; the exit code still reports the failure
	fail := func(code int, format string, a ...any) int {
		_, _ = fmt.Fprintf(stderr, "taskhub: "+format+"\n", a...)
		return code
	}
	parseFailed := func(err error, help string) int {
		if !errors.Is(err, flag.ErrHelp) {
			return fail(exitUsage, "%v\n%s", err, usage)
		}
		if _, err := fmt.Fprintln(stdout, strings.TrimSuffix(help, "\n")); err != nil {
			return fail(exitError, "write help: %v", err)
		}
		return 0
	}

	var hub string
	flags := newFlagSet("taskhub")
	flags.Func("hub", "", func(v string) error {
		if v == "" {
			return errors.New("the name is empty")
		}
		if hub != "" && v != hub {
			return fmt.Errorf("--hub is already %q", hub)
		}
		hub = v
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return parseFailed(err, help)
	}
	if flags.NArg() == 0 {
		return fail(exitUsage, "no command given\n%s", help)
	}

	name, rest := flags.Arg(0), flags.Args()[1:]
	cmd, ok := cmds[name]
	if !ok {
		return fail(exitUsage, "unknown command %q", name)
	}
	usageCode := exitUsage
	if name == "hook" { // Claude Code takes 2 from a hook as a wake or a refusal
		usageCode = 0
	}
	if hub != "" && envHub != "" && hub != envHub {
		return fail(usageCode, "--hub is %q but %s is %q", hub, hubEnv, envHub)
	}
	if hub == "" {
		hub = envHub
	}
	if hub != "" { // before any command uses it in a path
		if err := config.CheckName(hub); err != nil {
			return fail(usageCode, "hub %q: %v", hub, err)
		}
	}
	values := map[string]bool{}
	if cmd.help != "" {
		cmdFlags := newFlagSet(name)
		parsed := map[string]*bool{}
		for _, f := range cmd.flags {
			parsed[f] = cmdFlags.Bool(f, false, "")
		}
		if err := cmdFlags.Parse(rest); err != nil {
			return parseFailed(err, cmd.help)
		}
		for f, v := range parsed {
			values[f] = *v
		}
		rest = cmdFlags.Args()
	}
	if hub == "" && (cmd.noHub == nil || !cmd.noHub(values)) {
		return fail(usageCode, "%s needs a hub: use taskhub --hub NAME %s, or set %s", name, name, hubEnv)
	}
	return cmd.run(invocation{hub: hub, flags: values, args: rest, stdout: stdout, stderr: stderr})
}

// newFlagSet returns a flag set that prints nothing itself.
func newFlagSet(name string) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	return flags
}
