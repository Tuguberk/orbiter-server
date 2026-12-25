package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	jobTimeout       = 30 * time.Minute
	resultBytes      = 100 << 20 // total size of the result files of one job
	mailBytes        = 20 << 20  // of which at most this much is attached to the result e-mail
	jobMinutes       = int(jobTimeout / time.Minute)
	retentionSeconds = 7 * 24 * 60 * 60
)

// Limits on the size of a job, for e-mail and sessions alike.
const (
	maxSource   = 256 << 10 // text of a job
	maxExpanded = 512 << 10 // all commands together after the labels are filled in
	// Arguments travel on the command line of docker run, where Linux allows
	// 128 KiB for one argument.
	maxArgument = 120 << 10
	// The generated script refers to every argument by number and is itself one
	// argument, so their number is limited too.
	maxArguments = 10000
)

type pipeline struct {
	Steps    [][]string
	Estimate time.Duration
}

var (
	commandStart = regexp.MustCompile(`^(?:orbiter|orbiter\.out|\./orbiter(?:\.out)?|/usr/local/bin/orbiter|\$\(ORBITER\)|\$\{ORBITER\})(?:[ \t]|$)`)
	targetLabel  = regexp.MustCompile(`^[A-Za-z0-9_./-]+:$`)
	postProcess  = regexp.MustCompile(`^(?:\$[({]PDFLATEX[)}]|\$[({]OPEN[)}]|pdflatex|open)\s+[^\s]+\.(?:tex|pdf)$`)
	labelUse     = regexp.MustCompile(`\$\$[({]?|\$@|\$\(([^()]*)\)|\$\{([^{}]*)\}|\$[({]`)
)

// These keep their value whatever a job or a makefile says.
var fixedLabels = map[string]string{"ORBITER": "orbiter", "ORBITER_EXE_PATH": "/usr/local/bin/"}

func separates(line string) bool {
	return line == "---" || targetLabel.MatchString(line) || postProcess.MatchString(line)
}
func startsBlock(line string) bool { return separates(line) || commandStart.MatchString(line) }

// planner collects the steps of one job.
type planner struct {
	steps [][]string
	args  int
	left  int // bytes the expanded commands may still take
	job   *makefile
	files []File
	read  map[string]*makefile // input files already read
}

// A new executable at the start of a line or a standalone --- separates
// processes. Unprefixed continuation lines preserve existing multi-line jobs.
// A MAKE line runs targets of a makefile among the input files or in the text.
// Neither make nor a shell is run.
func parsePipeline(text string, files ...File) (pipeline, error) {
	var p pipeline
	if len(text) > maxSource {
		return p, fmt.Errorf("Job exceeds %d KiB. Put large data into an input file", maxSource>>10)
	}
	job, err := readMakefile("", text)
	if err != nil {
		return p, err
	}
	b := planner{left: maxExpanded, job: job, files: files, read: map[string]*makefile{}}
	var block []string
	flush := func() error {
		if len(block) == 0 {
			return nil
		}
		source := strings.Join(block, "\n")
		block = nil
		if e := b.step(source, job, ""); e != nil {
			return fmt.Errorf("Step %d: %w", len(b.steps)+1, e)
		}
		return nil
	}
	for _, raw := range job.loose {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "ESTIMATE ") {
			d, e := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(line, "ESTIMATE ")))
			if e != nil || d <= 0 || len(b.steps) > 0 || len(block) > 0 || p.Estimate != 0 {
				return p, fmt.Errorf("Put a single estimate such as ESTIMATE 3m before the commands")
			}
			p.Estimate = d
			continue
		}
		isMake := makeLine.MatchString(line)
		if isMake || startsBlock(line) {
			if e := flush(); e != nil {
				return p, e
			}
		}
		if isMake {
			if e := b.make(line); e != nil {
				return p, e
			}
		} else if !separates(line) {
			block = append(block, raw)
		}
	}
	if e := flush(); e != nil {
		return p, e
	}
	if len(b.steps) == 0 {
		return p, fmt.Errorf("Include at least one Orbiter command")
	}
	p.Steps = b.steps
	return p, nil
}

// step adds one Orbiter call. target is the makefile target it belongs to, if any.
func (b *planner) step(source string, m *makefile, target string) error {
	// Make accepts a backslash with nothing behind it, and so do we.
	if source = strings.TrimSpace(source); continues(source) {
		source = strings.TrimSuffix(source, `\`)
	}
	text, err := b.expand(source, m, target)
	if err != nil {
		return err
	}
	args, err := orbiterArgs(text)
	if err != nil {
		return err
	}
	for _, arg := range args {
		if len(arg) > maxArgument {
			return fmt.Errorf("One argument has %d KiB, the limit is %d KiB. Put the data into an input file", (len(arg)+1023)>>10, maxArgument>>10)
		}
	}
	if b.args += len(args) + 1; b.args > maxArguments {
		return fmt.Errorf("The job has more than %d arguments. Put quotation marks around long lists", maxArguments)
	}
	b.steps = append(b.steps, args)
	return nil
}

// expand fills in $(LABEL) and ${LABEL}, also inside the values of labels. In
// the recipe of a target, $@ is the target and $$ a dollar sign, as in make.
func (b *planner) expand(source string, m *makefile, target string) (string, error) {
	var out strings.Builder
	write := func(s string) error {
		if b.left -= len(s); b.left < 0 {
			return fmt.Errorf("The commands exceed %d KiB after the labels are filled in", maxExpanded>>10)
		}
		out.WriteString(s)
		return nil
	}
	var fill func(s string, path []string) error
	fill = func(s string, path []string) error {
		for {
			at := labelUse.FindStringSubmatchIndex(s)
			if at == nil {
				return write(s)
			}
			use := s[at[0]:at[1]]
			if e := write(s[:at[0]]); e != nil {
				return e
			}
			literal := "" // what a use that is not a label stands for
			rest := s[at[1]:]
			switch {
			case target == "" && (use == "$@" || strings.HasPrefix(use, "$$")):
				literal, rest = "$", s[at[0]+1:]
			case use == "$$":
				literal = "$"
			case use == "$@":
				literal = target
			}
			s = rest
			if literal != "" {
				if e := write(literal); e != nil {
					return e
				}
				continue
			}
			name := strings.Trim(use, "$(){}")
			if !labelName.MatchString(name) || strings.HasPrefix(use, "$$") {
				return fmt.Errorf("%q is not supported. Only labels such as $(NAME) are filled in", cut(use+s, 40))
			}
			value, ok := fixedLabels[name]
			if !ok {
				value, ok = m.vars[name]
			}
			if !ok {
				in := ""
				if len(path) > 0 {
					in = " (used in " + path[len(path)-1] + ")"
				}
				names := slices.Sorted(maps.Keys(m.vars))
				return fmt.Errorf("The label $(%s)%s is not defined. %s", name, in, closest("Defined labels", name, names))
			}
			if slices.Contains(path, name) {
				return fmt.Errorf("The label $(%s) refers to itself: %s", name, chain(path, name))
			}
			if len(path) >= maxNesting {
				return fmt.Errorf("The label $(%s) is nested too deeply", path[0])
			}
			// Every use costs a byte, so that empty labels cannot multiply for free.
			if b.left--; b.left < 0 {
				return write("")
			}
			if e := fill(value, append(path, name)); e != nil {
				return e
			}
		}
	}
	err := fill(source, nil)
	return out.String(), err
}

func (p pipeline) fingerprint(files []File) string {
	data, e := json.Marshal(struct {
		Steps [][]string
		Files []File
	}{p.Steps, files})
	check(e)
	return hash(string(data))
}
