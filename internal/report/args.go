package report

import (
	"fmt"
	"regexp"
	"strings"
)

// Arguments are the texts and flags of a command. A flag without a value has an empty one.
type Arguments struct {
	Texts []string
	Flags map[string][]string
}

// looksLikeFlag matches a word that was probably meant as a flag, and no text such as "- done".
var looksLikeFlag = regexp.MustCompile(`^--[a-z][a-z-]*(=\S*)?$`)

// usageError is an error in the arguments, which the usage of the command helps to correct.
type usageError string

func (e usageError) Error() string { return string(e) }

// BadUsage returns an error in the arguments. Execute adds the usage of the command to it.
func BadUsage(format string, a ...any) error {
	return usageError(fmt.Sprintf(format, a...))
}

// parse separates the flags of a command from its texts. Flags may stand anywhere before "--".
// Every other argument is a text and stays as it is, also with a dash at its start; only a single
// word that looks like an unknown flag is refused.
func parse(args []string, flags map[string]bool) (Arguments, error) {
	parsed := Arguments{Flags: map[string][]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			parsed.Texts = append(parsed.Texts, args[i+1:]...)
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		takesValue, known := flags[name]
		if !known || !strings.HasPrefix(arg, "--") {
			if looksLikeFlag.MatchString(arg) {
				return Arguments{}, BadUsage("%s is not a flag of this command. If it is a text, put -- before the texts, and all flags before that", arg)
			}
			parsed.Texts = append(parsed.Texts, arg)
			continue
		}
		switch {
		case hasValue && !takesValue:
			return Arguments{}, BadUsage("--%s takes no value", name)
		case takesValue && !hasValue:
			if i++; i == len(args) {
				return Arguments{}, BadUsage("--%s needs a value", name)
			}
			value = args[i]
		}
		parsed.Flags[name] = append(parsed.Flags[name], value)
	}
	for _, text := range parsed.Texts {
		if strings.TrimSpace(text) == "" {
			return Arguments{}, BadUsage("one of the texts is empty")
		}
	}
	return parsed, nil
}

// Count checks the number of texts. most is -1 if there is no limit.
func (a Arguments) Count(least, most int) error {
	switch n := len(a.Texts); {
	case n < least:
		return BadUsage("something is missing after the command")
	case most >= 0 && n > most:
		return BadUsage("too many arguments, first %q: put each whole text in single quotes", a.Texts[most])
	}
	return nil
}
