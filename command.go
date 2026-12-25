package main

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// splitWords splits a command line. Quotes group arguments but no variable
// expansion, substitution, globbing or shell evaluation occurs.
func splitWords(command string) ([]string, error) {
	if !utf8.ValidString(command) || strings.IndexByte(command, 0) >= 0 {
		return nil, errors.New("Use valid UTF-8 text without NUL characters.")
	}
	var args []string
	var word strings.Builder
	var quote rune
	var started, escaped bool
	flush := func() {
		if started {
			args = append(args, word.String())
			word.Reset()
			started = false
		}
	}
	for _, ch := range strings.ReplaceAll(command, "\r\n", "\n") {
		switch {
		case escaped:
			escaped = false
			if ch == '\n' {
				continue
			}
			// Keep LaTeX escapes and other literal backslashes inside double quotes.
			if quote == '"' && ch != '"' && ch != '\\' {
				word.WriteByte('\\')
			}
			word.WriteRune(ch)
			started = true
		case ch == '\\' && quote != '\'':
			escaped = true
		case quote != 0:
			if ch == quote {
				quote = 0
			} else {
				word.WriteRune(ch)
			}
		case ch == '\'' || ch == '"':
			quote = ch
			started = true
		case unicode.IsSpace(ch):
			flush()
		default:
			word.WriteRune(ch)
			started = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("Close the quotation marks or finish the line continuation.")
	}
	flush()
	return args, nil
}

// orbiterArgs splits a single Orbiter invocation and drops the program name.
func orbiterArgs(command string) ([]string, error) {
	args, err := splitWords(command)
	if err != nil {
		return nil, err
	}
	if len(args) > 0 {
		switch args[0] {
		case "orbiter", "orbiter.out", "./orbiter", "./orbiter.out", "/usr/local/bin/orbiter", "$(ORBITER)":
			args = args[1:]
		}
	}
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("Include Orbiter arguments between BEGIN ORBITER and END ORBITER.")
	}
	return args, nil
}
