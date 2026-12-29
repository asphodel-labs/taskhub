package report

import (
	"fmt"
	"regexp"
	"strings"
)

// arguments are the texts and flags of a command. A flag without a value has an empty one.
type arguments struct {
	texts []string
	flags map[string][]string
}

// looksLikeFlag matches a word that was probably meant as a flag, and no text such as "- done".
var looksLikeFlag = regexp.MustCompile(`^--[a-z][a-z-]*(=\S*)?$`)

// usageError is an error in the arguments, which the usage of the command helps to correct.
type usageError string

func (e usageError) Error() string { return string(e) }

func badUsage(format string, a ...any) error {
	return usageError(fmt.Sprintf(format, a...))
}

// parse separates the flags of a command from its texts. Flags may stand anywhere before "--".
// Every other argument is a text and stays as it is, also with a dash at its start; only a single
// word that looks like an unknown flag is refused.
func parse(args []string, flags map[string]bool) (arguments, error) {
	parsed := arguments{flags: map[string][]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			parsed.texts = append(parsed.texts, args[i+1:]...)
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		takesValue, known := flags[name]
		if !known || !strings.HasPrefix(arg, "--") {
			if looksLikeFlag.MatchString(arg) {
				return arguments{}, badUsage("%s is not a flag of this command. If it is a text, put -- before the texts, and all flags before that", arg)
			}
			parsed.texts = append(parsed.texts, arg)
			continue
		}
		switch {
		case hasValue && !takesValue:
			return arguments{}, badUsage("--%s takes no value", name)
		case takesValue && !hasValue:
			if i++; i == len(args) {
				return arguments{}, badUsage("--%s needs a value", name)
			}
			value = args[i]
		}
		parsed.flags[name] = append(parsed.flags[name], value)
	}
	for _, text := range parsed.texts {
		if strings.TrimSpace(text) == "" {
			return arguments{}, badUsage("one of the texts is empty")
		}
	}
	return parsed, nil
}

// count checks the number of texts. most is -1 if there is no limit.
func (a arguments) count(least, most int) error {
	switch n := len(a.texts); {
	case n < least:
		return badUsage("something is missing after the command")
	case most >= 0 && n > most:
		return badUsage("too many arguments, first %q: put each whole text in single quotes", a.texts[most])
	}
	return nil
}
