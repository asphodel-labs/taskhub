package pullreview

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
)

const (
	maxRows = 20_000   // of one file that the page shows
	maxFile = 32 << 20 // bytes of a file whose lines have notes, as in the reviews of agterm
)

// ErrCommit means that a text is not the full name of a commit.
var ErrCommit = errors.New("this is not a commit")

var commitName = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// Diff reads the changes between two commits of a clone. Commits returns them.
type Diff struct {
	Runner     execx.Runner
	Project    string
	Base, Head string
}

// File is a changed file.
type File struct {
	Path    string // the old one of a deleted file
	Old     string // the path before, if it was renamed or copied
	Status  string // A, C, D, M, R or T, as in git
	Added   int
	Removed int
	Binary  bool
	OldMode string // set with NewMode if the mode of a file changed
	NewMode string
}

// Hunk is one change with the lines around it.
type Hunk struct {
	Section string // what git names as its place, such as a function
	Rows    []Row
}

// Row is a line of a hunk. A removed line has no New, an added one no Old.
type Row struct {
	Old, New  int
	Text      string
	HTML      string // Text with colors
	NoNewline bool   // the file ends after it without a line break
}

func (d Diff) check() error {
	if !commitName.MatchString(d.Base) || !commitName.MatchString(d.Head) {
		return ErrCommit
	}
	return nil
}

func (d Diff) git(ctx context.Context, args ...string) (string, error) {
	return git(ctx, d.Runner, d.Project, gitTimeout, append([]string{"--literal-pathspecs", "-c", "core.quotePath=false"}, args...)...)
}

// Files returns the changed files, in the order of git.
func (d Diff) Files(ctx context.Context) ([]File, error) {
	if err := d.check(); err != nil {
		return nil, err
	}
	out, err := d.git(ctx, "diff", "--raw", "--numstat", "-z", "--no-abbrev", "--no-ext-diff", "--no-textconv", "--find-renames", d.Base, d.Head)
	if err != nil {
		return nil, err
	}
	return parseFiles(out)
}

// parseFiles reads the list of git: first each file with its modes, then each one again with its numbers of lines.
func parseFiles(out string) (files []File, err error) {
	parts := strings.Split(out, "\x00")
	next := func() string {
		if len(parts) == 0 {
			err = errors.New("the list of files from git ends too early")
			return ""
		}
		part := parts[0]
		parts = parts[1:]
		return part
	}
	at := map[string]int{}
	for err == nil && len(parts) > 0 && parts[0] != "" {
		head := next()
		if fields := strings.Fields(head); strings.HasPrefix(head, ":") {
			if len(fields) != 5 {
				return nil, fmt.Errorf("git listed %q", head)
			}
			f := File{Status: fields[4][:1], Path: next()}
			if f.Status == "R" || f.Status == "C" {
				f.Old, f.Path = f.Path, next()
			}
			if from, to := fields[0][1:], fields[1]; from != to && f.Status != "A" && f.Status != "D" {
				f.OldMode, f.NewMode = from, to
			}
			at[f.Path] = len(files)
			files = append(files, f)
			continue
		}
		numbers := strings.SplitN(head, "\t", 3)
		if len(numbers) != 3 {
			return nil, fmt.Errorf("git counted %q", head)
		}
		path := numbers[2]
		if path == "" { // of a renamed file: the old and the new path follow
			next()
			path = next()
		}
		i, known := at[path]
		if !known {
			return nil, fmt.Errorf("git counted the unknown file %q", path)
		}
		files[i].Added, files[i].Removed, files[i].Binary = number(numbers[0], 0), number(numbers[1], 0), numbers[0] == "-"
	}
	return files, err
}

// Hunks returns the changes of one file without colors. old is its path before, or "" if that is the same. tooLarge says that
// there are more lines than the page can show.
func (d Diff) Hunks(ctx context.Context, path, old string) (hunks []Hunk, tooLarge bool, err error) {
	if err := d.check(); err != nil {
		return nil, false, err
	}
	paths := []string{path}
	if old != "" {
		paths = append(paths, old)
	}
	out, err := d.git(ctx, append([]string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--find-renames", "--src-prefix=a/", "--dst-prefix=b/", "--unified=3", "--inter-hunk-context=0", d.Base, d.Head, "--"}, paths...)...)
	if err != nil {
		return nil, false, err
	}
	if old == "" {
		old = path
	}
	hunks, tooLarge = parseHunks(only(out, "diff --git "+quoted("a/"+old)+" "+quoted("b/"+path)))
	return hunks, tooLarge, nil
}

// only returns the part of a diff that begins with this line. Git also gives the files of a folder that has the name of a removed file.
func only(diff, head string) string {
	const start = "\ndiff --git " // lines of files have another character before it
	var parts []string
	for part := range strings.SplitSeq("\n"+diff, start) {
		if part != "" {
			parts = append(parts, strings.TrimPrefix(start, "\n")+part)
		}
	}
	if len(parts) == 1 {
		return diff
	}
	var own strings.Builder // two parts if a file became a link
	for _, part := range parts {
		if line, _, _ := strings.Cut(part, "\n"); line == head {
			own.WriteString(part + "\n")
		}
	}
	return own.String()
}

// quoted writes a name as git does with core.quotePath=false.
func quoted(name string) string {
	var b strings.Builder
	for _, c := range []byte(name) {
		if at := strings.IndexByte("\a\b\t\n\v\f\r\"\\", c); at >= 0 {
			b.WriteString(`\` + `abtnvfr"\`[at:at+1])
		} else if c < ' ' || c == 0x7f {
			fmt.Fprintf(&b, `\%03o`, c)
		} else {
			b.WriteByte(c)
		}
	}
	if b.Len() == len(name) {
		return name
	}
	return `"` + b.String() + `"`
}

func parseHunks(diff string) (hunks []Hunk, tooLarge bool) {
	left, right, old, now, rows := 0, 0, 0, 0, 0 // lines of the hunk that are still to come, and the next numbers
	for line := range strings.SplitSeq(diff, "\n") {
		if strings.HasPrefix(line, `\`) && len(hunks) > 0 {
			last := &hunks[len(hunks)-1]
			last.Rows[len(last.Rows)-1].NoNewline = true
			continue
		}
		if left <= 0 && right <= 0 {
			if m := hunkHeader.FindStringSubmatchIndex(line); m != nil {
				f := hunkHeader.FindStringSubmatch(line)
				old, left, now, right = number(f[1], 0), number(f[2], 1), number(f[3], 0), number(f[4], 1)
				hunks = append(hunks, Hunk{Section: strings.TrimSpace(line[m[1]:])})
			}
			continue
		}
		if rows++; rows > maxRows {
			return nil, true
		}
		var row Row
		if line != "" { // git can leave out the space of an empty line
			row.Text = line[1:]
		}
		if !strings.HasPrefix(line, "+") {
			row.Old = old
			old, left = old+1, left-1
		}
		if !strings.HasPrefix(line, "-") {
			row.New = now
			now, right = now+1, right-1
		}
		last := &hunks[len(hunks)-1]
		last.Rows = append(last.Rows, row)
	}
	return hunks, false
}

// FileLines returns the text of the lines first to last of a changed file, also of those that no hunk shows.
func (d Diff) FileLines(ctx context.Context, f File, side github.Side, first, last int) (string, bool) {
	commit, path := d.Head, f.Path
	if side == github.Left {
		commit = d.Base
		if f.Old != "" {
			path = f.Old
		}
	}
	text := d.blob(ctx, commit, path, maxFile)
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if text == "" || first < 1 || last < first || last > len(lines) {
		return "", false
	}
	return strings.Join(lines[first-1:last], "\n"), true
}

// Lines returns the text of the lines first to last on one side, and whether one hunk shows all of them.
func Lines(hunks []Hunk, side github.Side, first, last int) (string, bool) {
	if first < 1 || last < first {
		return "", false
	}
	for _, hunk := range hunks {
		var texts []string
		for _, row := range hunk.Rows {
			n := row.New
			if side == github.Left {
				n = row.Old
			}
			if first <= n && n <= last {
				texts = append(texts, row.Text)
			}
		}
		if len(texts) == last-first+1 {
			return strings.Join(texts, "\n"), true
		}
	}
	return "", false
}
