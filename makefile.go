package main

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// A makefile is read, never executed: neither make nor a shell runs. Only
// NAME=value definitions, targets, prerequisites and recipe lines are used.
type makefile struct {
	name    string // file name, or "" for the text of the job itself
	vars    map[string]string
	targets map[string]*target
	order   []string // target names as they appear
	loose   []string // lines of a job text that belong to no target
	grouped bool     // recipes belong to targets and wait for a MAKE line
}

type target struct {
	needs    string   // prerequisites, labels not yet filled in
	recipe   []string // one entry per command, continuation lines included
	indented bool     // its recipe is indented, so an unindented line ends it
	reopened bool     // named by another rule, whose recipe replaces this one
}

// Labels and targets may be nested this deep. Nobody writes that by hand.
const maxNesting = 200

var (
	labelName  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	definition = regexp.MustCompile(`^(?:export[ \t]+)?([A-Za-z0-9_][A-Za-z0-9_.-]*)[ \t]*(::?:?|\+|\?)?=(.*)$`)
	targetName = regexp.MustCompile(`^[A-Za-z0-9_.%/][A-Za-z0-9_.%/+@-]*$`)
	rule       = regexp.MustCompile(`^([A-Za-z0-9_.%/][A-Za-z0-9_.%/+@ \t-]*):([^=:].*)?$`)
	makeLine   = regexp.MustCompile(`^[ \t]*MAKE(?:[ \t]+[^ \t=:+?].*)?$`)
	directive  = regexp.MustCompile(`^(?:ifeq|ifneq|ifdef|ifndef|define)\b`)
	shellSigns = ";|&<>"
)

func isMakefile(name string) bool {
	low := strings.ToLower(name)
	return low == "makefile" || low == "gnumakefile" || strings.HasSuffix(low, ".mk") || strings.HasSuffix(low, ".makefile")
}

// continues reports whether a line ends in a backslash that is not itself escaped.
func continues(s string) bool {
	return (len(s)-len(strings.TrimRight(s, `\`)))%2 == 1
}

// unquoted finds the first of the given characters that is neither quoted nor
// escaped (or -1) and the quotation mark still open at the end of s. quote is
// the one open at its start. The quoting rules are those of splitWords.
func unquoted(s, chars string, quote byte) (int, byte) {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quote != '\'':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case strings.IndexByte(chars, c) >= 0:
			return i, 0
		}
	}
	return -1, quote
}

func dropComment(s string) string {
	if i, _ := unquoted(s, "#", 0); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// readMakefile splits a makefile, or the text of a job when name is empty. All
// definitions are collected first, so they may follow their use.
func readMakefile(name, text string) (*makefile, error) {
	m := &makefile{name: name, vars: map[string]string{}, targets: map[string]*target{}}
	lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n"), "\n")
	for i := range lines {
		// A space after a backslash is invisible and never meant.
		lines[i] = strings.TrimRight(lines[i], " \t\r")
	}
	file := name != ""
	m.grouped = file || slices.ContainsFunc(lines, makeLine.MatchString)
	var cur []*target // the targets whose recipe is being read
	open := false     // the line above ends in a backslash
	quote := byte(0)  // quotation mark left open by the lines of a command
	i := 0
	joined := func() string {
		s := strings.TrimSpace(lines[i])
		for continues(s) && i+1 < len(lines) {
			i++
			s = strings.TrimSuffix(s, `\`) + " " + strings.TrimSpace(lines[i])
		}
		if continues(s) {
			s = strings.TrimSuffix(s, `\`)
		}
		return s
	}
	for ; i < len(lines); i++ {
		raw, line := lines[i], strings.TrimSpace(lines[i])
		if line == "" {
			open = false
			continue
		}
		tab := raw[0] == '\t'
		if line[0] == '#' {
			if file && !open && !tab {
				joined() // make continues such a comment after a backslash
			}
			open = open && continues(line)
			continue
		}
		// Behind a backslash or inside quotes, NAME=value is an argument. After
		// a tab it is a shell command of the recipe.
		if definition.MatchString(line) && !open && quote == 0 && !(m.grouped && tab && cur != nil) {
			d := definition.FindStringSubmatch(joined())
			m.define(d[1], d[2], dropComment(d[3]))
			continue
		}
		if m.grouped && !file {
			if makeLine.MatchString(line) {
				m.loose = append(m.loose, joined())
				cur, open, quote = nil, false, 0
				continue
			}
			if line == "---" || strings.HasPrefix(line, "ESTIMATE ") {
				cur, open = nil, false
			}
		}
		if m.grouped && !tab && quote == 0 && rule.MatchString(line) {
			r := rule.FindStringSubmatch(dropComment(joined()))
			cur, open = nil, false
			if r != nil {
				cur = m.rule(r[1], r[2])
			}
			continue
		}
		indented := tab || raw[0] == ' '
		first := cur != nil && (len(cur[0].recipe) == 0 || cur[0].reopened)
		// Mail programs may remove the indentation of a pasted makefile.
		if cur != nil && (open || indented || !file && (first || !cur[0].indented)) {
			for _, t := range cur {
				if first {
					t.indented = indented
				}
				t.command(raw, open)
			}
			open = continues(line)
			continue
		}
		cur = nil
		if file {
			if directive.MatchString(line) {
				return m, fmt.Errorf("Line %d of %s: %s is not supported. Use plain NAME=value lines and targets", i+1, name, strings.Fields(line)[0])
			}
			open = false
			continue // include, vpath and the like
		}
		m.loose = append(m.loose, raw)
		if startsBlock(line) {
			quote = 0
		}
		_, quote = unquoted(line, "", quote)
		open = continues(line)
	}
	return m, nil
}

func (m *makefile) define(name, op, value string) {
	if _, fixed := fixedLabels[name]; fixed {
		return
	}
	old, defined := m.vars[name]
	switch {
	case op == "?" && defined:
		return
	case op == "+" && defined:
		value = old + " " + value
	}
	m.vars[name] = value
}

func (m *makefile) rule(names, rest string) (list []*target) {
	needs, command, _ := strings.Cut(rest, ";")
	for _, name := range strings.Fields(names) {
		t := m.targets[name]
		if t == nil {
			t = &target{}
			m.targets[name] = t
			m.order = append(m.order, name)
		}
		t.needs += " " + needs
		t.reopened = len(t.recipe) > 0
		if strings.TrimSpace(command) != "" {
			t.command(command, false)
		}
		list = append(list, t)
	}
	return
}

func (t *target) command(line string, open bool) {
	if t.reopened { // as in make, the last recipe of a target counts
		t.recipe, t.reopened = nil, false
	}
	if n := len(t.recipe); open && n > 0 {
		t.recipe[n-1] += "\n" + line
	} else {
		t.recipe = append(t.recipe, line)
	}
}

// title names the source in messages.
func (m *makefile) title() string {
	if m.name == "" {
		return "the job text"
	}
	return m.name
}

// make plans one MAKE line. Like one call of make, it builds a target once.
func (b *planner) make(line string) error {
	words, err := splitWords(dropComment(line))
	if err != nil {
		return err
	}
	file := ""
	var names []string
	for i := 1; i < len(words); i++ {
		switch w := words[i]; {
		case w == "-f" && file == "" && i+1 < len(words):
			i++
			file = words[i]
		case strings.HasPrefix(w, "-"):
			return fmt.Errorf("Write MAKE target or MAKE -f filename target. %q cannot be used here", w)
		case strings.Contains(w, "="):
			return fmt.Errorf("Put %s on a line of its own, not on the MAKE line", w)
		default:
			names = append(names, w)
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("Name a target after MAKE, for example MAKE report")
	}
	done := map[*target]bool{}
	for _, name := range names {
		m, err := b.source(file, name)
		if err != nil {
			return err
		}
		ran, err := b.target(m, name, done, nil)
		if err != nil {
			return err
		}
		if !ran {
			return fmt.Errorf("Target %s has no orbiter command, so there is nothing to run", name)
		}
	}
	return nil
}

// source picks the makefile for a target: the named file, else the job text if
// it defines the target, else the only makefile among the input files.
func (b *planner) source(file, name string) (*makefile, error) {
	if file == "" {
		if b.job.targets[name] != nil {
			return b.job, nil
		}
		var found []string
		for _, f := range b.files {
			if isMakefile(f.Name) {
				found = append(found, f.Name)
			}
		}
		switch {
		case len(found) == 1:
			file = found[0]
		case len(found) > 1:
			return nil, fmt.Errorf("There are several makefiles: %s. Choose one with MAKE -f filename %s", brief(found), name)
		case len(b.job.order) > 0:
			return b.job, nil
		default:
			return nil, fmt.Errorf("MAKE %s needs a makefile. Add a file named makefile or ending in .mk, or name another file with MAKE -f filename %s", name, name)
		}
	}
	if m := b.read[file]; m != nil {
		return m, nil
	}
	i := slices.IndexFunc(b.files, func(f File) bool { return f.Name == file })
	if i < 0 {
		return nil, fmt.Errorf("MAKE -f: there is no file named %s. Files: %s", file, brief(inputNames(b.files)))
	}
	m, err := readMakefile(file, string(b.files[i].Data))
	if err != nil {
		return nil, err
	}
	for k, v := range b.job.vars { // the job text overrides the makefile
		m.vars[k] = v
	}
	b.read[file] = m
	return m, nil
}

// target plans the prerequisites of a target and then its recipe. It reports
// whether that included an orbiter command.
func (b *planner) target(m *makefile, name string, done map[*target]bool, path []string) (bool, error) {
	t := m.targets[name]
	if t == nil {
		return false, fmt.Errorf("There is no target %s in %s. %s", name, m.title(), closest("Targets", name, m.names()))
	}
	if slices.Contains(path, name) {
		return false, fmt.Errorf("Target %s depends on itself: %s", name, chain(path, name))
	}
	if ran, ok := done[t]; ok {
		return ran, nil
	}
	if len(path) >= maxNesting {
		return false, fmt.Errorf("Target %s has too many levels of prerequisites", path[0])
	}
	fail := func(err error) (bool, error) { return false, fmt.Errorf("Target %s: %w", name, err) }
	if strings.Contains(t.needs, "=") {
		return fail(fmt.Errorf("a label set for one target only is not supported. Put NAME=value on a line of its own"))
	}
	needs, err := b.expand(t.needs, m, name)
	if err != nil {
		return fail(err)
	}
	ran := false
	for _, need := range strings.Fields(needs) {
		if m.targets[need] == nil {
			continue // a file, not a target
		}
		r, err := b.target(m, need, done, append(path, name))
		if err != nil {
			return false, err
		}
		ran = ran || r
	}
	for _, line := range t.recipe {
		r, err := b.command(m, name, line)
		if err != nil {
			return fail(err)
		}
		ran = ran || r
	}
	done[t] = ran
	return ran, nil
}

// command plans one recipe line. PDFs are compiled automatically and echo has
// no reader, so only orbiter lines become steps.
func (b *planner) command(m *makefile, name, line string) (bool, error) {
	cmd := strings.TrimLeft(line, "@-+ \t")
	if cmd == "" || cmd[0] == '#' {
		return false, nil
	}
	word, rest := cutWord(cmd)
	switch word {
	case "$(PDFLATEX)", "${PDFLATEX}", "$(OPEN)", "${OPEN}":
		return false, nil // whatever the makefile sets them to
	}
	// The program may come from a label, for example $(LATEX) or $(ORBITER).
	program, err := b.expand(word, m, name)
	if err != nil {
		return false, err
	}
	word, more := cutWord(strings.TrimSpace(program))
	rest = more + rest
	for i := 0; i < len(rest); i++ { // a comment starts a word, as in a shell
		n, _ := unquoted(rest[i:], "#", 0)
		if n < 0 {
			break
		}
		if i += n; i == 0 || strings.IndexByte(" \t\n", rest[i-1]) >= 0 {
			rest = rest[:i]
		}
	}
	sign, _ := unquoted(rest, shellSigns, 0)
	switch path.Base(word) {
	case "pdflatex", "open":
		return false, nil
	case "echo":
		if sign < 0 {
			return false, nil
		}
	case "orbiter", "orbiter.out":
		if sign < 0 {
			return true, b.step("orbiter "+rest, m, name)
		}
	}
	if sign >= 0 && slices.Contains([]string{"echo", "orbiter", "orbiter.out"}, path.Base(word)) {
		return false, fmt.Errorf("%q is a shell feature and no shell is run. Remove it from the %s line", rest[sign:sign+1], path.Base(word))
	}
	shown, _, _ := strings.Cut(strings.TrimSpace(line), "\n")
	return false, fmt.Errorf("the command %q cannot be run. Only orbiter lines are run, and pdflatex, open and echo lines are skipped", cut(shown, 80))
}

func cutWord(s string) (word, rest string) {
	if i := strings.IndexAny(s, " \t\n"); i >= 0 {
		return strings.TrimSuffix(s[:i], `\`), s[i:]
	}
	return s, ""
}

// names lists the targets a user may choose. Special targets such as .PHONY and
// pattern rules are not among them.
func (m *makefile) names() []string {
	names := []string{}
	for _, n := range m.order {
		if n[0] != '.' && !strings.Contains(n, "%") {
			names = append(names, n)
		}
	}
	return names
}

type makefileInfo struct {
	Name    string   `json:"name"`
	Targets []string `json:"targets"`
	Error   string   `json:"error"`
}

func describeMakefile(f File) makefileInfo {
	m, err := readMakefile(f.Name, string(f.Data))
	info := makefileInfo{Name: f.Name, Targets: m.names()}
	if err != nil {
		info.Targets, info.Error = []string{}, err.Error()
	} else if len(info.Targets) == 0 {
		info.Error = "No targets found in " + f.Name
	}
	return info
}

func chain(path []string, name string) string {
	path = path[slices.Index(path, name):]
	return strings.Join(append(slices.Clone(path[:min(len(path), 8)]), name), " -> ")
}

func brief(names []string) string {
	const show = 6
	if len(names) > show {
		return strings.Join(names[:show], ", ") + fmt.Sprintf(" and %d more", len(names)-show)
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// closest lists names for an error message, those that begin most like the
// wanted one first.
func closest(what, want string, names []string) string {
	want = strings.ToLower(want)
	same := func(s string) (n int) {
		s = strings.ToLower(s)
		for n < len(s) && n < len(want) && s[n] == want[n] {
			n++
		}
		return
	}
	names = slices.Clone(names)
	sort.SliceStable(names, func(i, j int) bool { return same(names[i]) > same(names[j]) })
	return what + ": " + brief(names)
}
