package main

import (
	"encoding/json"
	"fmt"
	"regexp"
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

type pipeline struct {
	Steps    [][]string
	Estimate time.Duration
}

var (
	commandStart      = regexp.MustCompile(`^(?:orbiter|orbiter\.out|\./orbiter(?:\.out)?|/usr/local/bin/orbiter|\$\(ORBITER\))(?:[ \t]|$)`)
	literalDefinition = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_]*)[ \t]*:?=[ \t]*(.*)$`)
	variable          = regexp.MustCompile(`\$\(([a-zA-Z_][a-zA-Z0-9_]*)\)`)
	targetLabel       = regexp.MustCompile(`^[A-Za-z0-9_./-]+:$`)
	postProcess       = regexp.MustCompile(`^(?:\$\(PDFLATEX\)|\$\(OPEN\)|pdflatex|open)\s+[^\s]+\.(?:tex|pdf)$`)
)

// A new executable at the start of a line or a standalone --- separates
// processes. Unprefixed continuation lines preserve existing multi-line jobs.
// Make-style literals are substituted once. Neither make nor a shell is run.
func parsePipeline(text string) (pipeline, error) {
	var p pipeline
	if len(text) > 32<<10 {
		return p, fmt.Errorf("Job exceeds 32 KiB")
	}
	vars := map[string]string{"ORBITER": "orbiter", "ORBITER_EXE_PATH": "/usr/local/bin/"}
	var block []string
	total := 0
	flush := func() error {
		if len(block) == 0 {
			return nil
		}
		source := strings.Join(block, "\n")
		block = nil
		var expanded strings.Builder
		last := 0
		for _, match := range variable.FindAllStringSubmatchIndex(source, -1) {
			key := source[match[2]:match[3]]
			val, ok := vars[key]
			if !ok {
				return fmt.Errorf("Step %d needs a literal definition for %s", len(p.Steps)+1, key)
			}
			expanded.WriteString(source[last:match[0]])
			expanded.WriteString(val)
			if expanded.Len() > 32<<10 {
				return fmt.Errorf("Expanded job exceeds 32 KiB")
			}
			last = match[1]
		}
		expanded.WriteString(source[last:])
		total += expanded.Len()
		if total > 32<<10 {
			return fmt.Errorf("Expanded job exceeds 32 KiB")
		}
		args, err := orbiterArgs(expanded.String())
		if err != nil {
			return fmt.Errorf("Step %d: %w", len(p.Steps)+1, err)
		}
		p.Steps = append(p.Steps, args)
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "ESTIMATE ") {
			d, e := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(line, "ESTIMATE ")))
			if e != nil || d <= 0 || len(p.Steps) > 0 || len(block) > 0 || p.Estimate != 0 {
				return p, fmt.Errorf("Put a single estimate such as ESTIMATE 3m before the commands")
			}
			p.Estimate = d
			continue
		}
		if line == "---" || targetLabel.MatchString(line) || postProcess.MatchString(line) || commandStart.MatchString(line) || literalDefinition.MatchString(line) {
			if e := flush(); e != nil {
				return p, e
			}
			if line == "---" || targetLabel.MatchString(line) || postProcess.MatchString(line) {
				continue
			}
			if match := literalDefinition.FindStringSubmatch(line); match != nil {
				val := match[2]
				for strings.HasSuffix(val, "\\") && i+1 < len(lines) {
					i++
					val = strings.TrimSuffix(val, "\\") + " " + strings.TrimSpace(lines[i])
				}
				if match[1] != "ORBITER" && match[1] != "ORBITER_EXE_PATH" {
					vars[match[1]] = val
				}
				continue
			}
		}
		block = append(block, raw)
	}
	if e := flush(); e != nil {
		return p, e
	}
	if len(p.Steps) == 0 {
		return p, fmt.Errorf("Include at least one Orbiter command")
	}
	return p, nil
}

func (p pipeline) fingerprint(files []File) string {
	data, e := json.Marshal(struct {
		Steps [][]string
		Files []File
	}{p.Steps, files})
	check(e)
	return hash(string(data))
}
