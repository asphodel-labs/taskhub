// Command taskhub runs task hubs for coding agents inside agterm.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
)

const (
	hubEnv = "TASKHUB_HUB"
	usage  = "usage: taskhub [--hub NAME] COMMAND [ARGUMENT ...]"

	exitError = 1
	exitUsage = 2
)

// invocation is what a subcommand gets to work with.
type invocation struct {
	hub            string // empty only for the commands that run without a hub
	args           []string
	stdout, stderr io.Writer
}

// command is one subcommand.
type command struct {
	// noHub reports whether these arguments run without a hub; nil means never.
	noHub func(args []string) bool
	// run does the work and returns the exit code; nil means not implemented yet.
	run func(invocation) int
}

var commands = map[string]command{
	// user
	"up":     {noHub: hasFlag("all")},
	"down":   {},
	"status": {noHub: func([]string) bool { return true }},

	// task agent
	"stage":   {},
	"plan":    {},
	"need":    {},
	"finish":  {},
	"moved":   {},
	"reply":   {},
	"history": {}, // also the router's

	// router
	"tasks":    {},
	"projects": {},
	"show":     {},
	"start":    {},
	"forward":  {},
	"offer":    {},
	"answer":   {},
	"say":      {},
	"ask":      {},
	"settle":   {},

	// internal
	"hook":   {},
	"serve":  {noHub: hasFlag("demo")},
	"launch": {},
}

func main() {
	os.Exit(dispatch(commands, os.Args[1:], os.Getenv(hubEnv), os.Stdout, os.Stderr))
}

// dispatch finds the hub and the subcommand, runs it and returns the exit code.
func dispatch(cmds map[string]command, args []string, envHub string, stdout, stderr io.Writer) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "taskhub: "+format+"\n", a...)
		return exitUsage
	}

	flags := flag.NewFlagSet("taskhub", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	hub := flags.String("hub", "", "")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, usage)
		return 0
	} else if err != nil {
		return fail("%v\n%s", err, usage)
	}
	if flags.NArg() == 0 {
		return fail("no command given\n%s", usage)
	}

	name, rest := flags.Arg(0), flags.Args()[1:]
	cmd, ok := cmds[name]
	if !ok {
		return fail("unknown command %q", name)
	}
	if *hub != "" && envHub != "" && *hub != envHub {
		return fail("--hub is %q but %s is %q", *hub, hubEnv, envHub)
	}
	if *hub == "" {
		*hub = envHub
	}
	if *hub == "" && (cmd.noHub == nil || !cmd.noHub(rest)) {
		return fail("%s needs a hub: use taskhub --hub NAME %s, or set %s", name, name, hubEnv)
	}
	if cmd.run == nil {
		fmt.Fprintf(stderr, "taskhub: %s is not implemented yet\n", name)
		return exitError
	}
	return cmd.run(invocation{hub: *hub, args: rest, stdout: stdout, stderr: stderr})
}

// hasFlag returns a check for a boolean flag among a subcommand's arguments.
func hasFlag(name string) func([]string) bool {
	return func(args []string) bool {
		return slices.Contains(args, "--"+name) || slices.Contains(args, "-"+name)
	}
}
