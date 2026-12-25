package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Remote Magma, worker side. Orbiter calls "magma FILE", which in the container
// is a small script (sandbox/Dockerfile). The container has no network, so the
// script prints a marker line on stderr and waits on a named pipe. The worker
// takes the marker out of the transcript, reads FILE with docker exec, gets the
// answer (magma.go describes the other half), writes the output file into the
// job directory and releases the script.
//
// The marker holds a random nonce, so output that merely looks like a marker
// does nothing. The nonce is no secret from a determined user, who may reach a
// shell inside the sandbox. All they can win is a Magma run of their own code,
// which every member may have anyway. File names and code are checked as
// hostile input from here on.

var errNoMagma = errors.New("This step needs Magma, but no Magma machine is connected right now.")

func (a *App) startMagmaWorker() {
	a.exec("DELETE FROM magma_tasks") // the jobs that waited for these are gone
	a.magmaAnswer = newWaker()
	if err := listen(a.dir, "magma_answer", a.magmaAnswer.notify); err != nil {
		log.Printf("Magma pipe unavailable, falling back to polling: %v", err)
	}
}

// magmaJob gives one job access to Magma. It travels in the context, because
// containers also run without a queue (tests), and then there is no Magma.
type magmaJob struct {
	app    *App
	cutOff atomic.Bool // the job's time ran out while it waited for Magma
}
type magmaKey struct{}

func (m *magmaJob) attach(ctx context.Context) context.Context {
	return context.WithValue(ctx, magmaKey{}, m)
}
func magmaFrom(ctx context.Context) *magmaJob {
	m, _ := ctx.Value(magmaKey{}).(*magmaJob)
	return m
}

// solve returns the output file for a Magma file, from the store or from a
// connected machine.
func (m *magmaJob) solve(ctx context.Context, code []byte) ([]byte, error) {
	a, key := m.app, hash(string(code))
	if answer := a.storedMagma(key); answer != nil {
		return answer, nil
	}
	if !a.magmaConnected() {
		return nil, errNoMagma
	}
	id := a.joinMagma(key, code)
	defer a.leaveMagma(id)
	a.wakeMagma()
	for {
		wake := a.magmaAnswer.C()
		a.requeueMagma(0)
		task := a.one("SELECT state,note FROM magma_tasks WHERE id=?", id)
		switch task["state"] {
		case "done":
			if answer := a.storedMagma(key); answer != nil {
				return answer, nil
			}
			return nil, errors.New("The stored Magma answer is gone. Run the job again.")
		case "failed":
			return nil, errors.New(task["note"].(string))
		case "queued":
			if !a.magmaConnected() {
				return nil, errNoMagma
			}
		}
		select {
		case <-wake:
		case <-time.After(magmaTick):
		case <-ctx.Done():
			m.cutOff.Store(errors.Is(ctx.Err(), context.DeadlineExceeded))
			return nil, ctx.Err()
		}
	}
}

func (a *App) storedMagma(key string) []byte {
	row := a.one("SELECT used,answer FROM magma_answers WHERE hash=?", key)
	if row == nil {
		return nil
	}
	// SQLite rewrites the whole row, so once a day is enough.
	if row["used"].(int64) < now()-86400 {
		a.exec("UPDATE magma_answers SET used=? WHERE hash=?", now(), key)
	}
	return row["answer"].([]byte)
}

// Jobs that need the same code at the same time share one task. It counts them
// and disappears with the last one, which is also how a task is cancelled.
func (a *App) joinMagma(key string, code []byte) (id int64) {
	tx, err := a.db.Begin()
	check(err)
	defer tx.Rollback()
	if tx.QueryRow("UPDATE magma_tasks SET waiting=waiting+1 WHERE hash=? AND state IN ('queued','assigned') RETURNING id", key).Scan(&id) != nil {
		check(tx.QueryRow("INSERT INTO magma_tasks(hash,code) VALUES(?,?) RETURNING id", key, code).Scan(&id))
	}
	check(tx.Commit())
	return id
}
func (a *App) leaveMagma(id int64) {
	a.exec("UPDATE magma_tasks SET waiting=waiting-1 WHERE id=?", id)
	a.exec("DELETE FROM magma_tasks WHERE id=? AND waiting<=0", id)
}

// magmaBridge connects one container to its job's Magma access. It is the
// container's stderr. Requests are answered one after the other.
type magmaBridge struct {
	job       *magmaJob
	container string
	nonce     string
	stderr    *markerFilter
	requests  chan string
	stop      context.CancelFunc
	stopped   chan struct{}
}

func (m *magmaJob) bridge(ctx context.Context, container string, terminal io.Writer) *magmaBridge {
	b := &magmaBridge{job: m, container: container, nonce: token(16), requests: make(chan string, 8), stopped: make(chan struct{})}
	b.stderr = &markerFilter{out: terminal, marker: []byte("@magma:" + b.nonce + ":"), found: func(request string) {
		select {
		case b.requests <- request:
		default: // Orbiter waits for each answer, so this is a flood
		}
	}}
	ctx, b.stop = context.WithCancel(ctx)
	go func() {
		defer close(b.stopped)
		for {
			select {
			case request := <-b.requests:
				b.handle(ctx, request)
			case <-ctx.Done():
				return
			}
		}
	}()
	return b
}

// close is called when the container has ended.
func (b *magmaBridge) close() {
	b.stop()
	<-b.stopped
	b.stderr.flush()
}

var magmaPid = regexp.MustCompile(`^[0-9]{1,10}$`)

// handle serves "PID FILE". The script waits on the pipe /tmp/magma.PID.
func (b *magmaBridge) handle(ctx context.Context, request string) {
	pid, file, _ := strings.Cut(request, " ")
	if !magmaPid.MatchString(pid) {
		return
	}
	verdict := "ok"
	if err := b.answer(ctx, pid, file); err != nil {
		if ctx.Err() != nil {
			return
		}
		b.stderr.say(err.Error())
		verdict = "failed"
	}
	b.exec(ctx, nil, 0, `printf '%s\n' "$2" >"/tmp/magma.$1"`, pid, verdict)
}

func (b *magmaBridge) answer(ctx context.Context, pid, file string) error {
	if !safeName(file) {
		return errors.New("The name of the Magma file must be a plain file name.")
	}
	b.stderr.say(file + " needs Magma. Waiting for the answer.")
	code, err := b.exec(ctx, nil, magmaCodeBytes+1, `test -f "./$1" && ! test -L "./$1" && head -c "$2" "./$1"`, file, fmt.Sprint(magmaCodeBytes+1))
	if err != nil {
		return fmt.Errorf("%s could not be read.", file)
	}
	if len(code) > magmaCodeBytes {
		return fmt.Errorf("%s is larger than %d MiB.", file, magmaCodeBytes>>20)
	}
	target, err := magmaOutput(code)
	if err != nil {
		return err
	}
	answer, err := b.job.solve(ctx, code)
	if err != nil {
		return err
	}
	if _, err = b.exec(ctx, answer, 0, placeAnswer, pid, target); err != nil {
		return errors.New("The answer could not be written. The job's work space may be full.")
	}
	b.stderr.say(fmt.Sprintf("Answer received, %s (%d bytes).", target, len(answer)))
	return nil
}

// The file appears complete or not at all. /tmp/magma.new tells run_step that
// this answer changed something, so that a repeated step can get further.
const placeAnswer = `
set -eu
new=.magma.$1
trap 'rm -f "$new"' EXIT
cat >"$new"
cmp -s "$new" "./$2" || : >/tmp/magma.new
mv -fT "$new" "./$2"
`

var magmaOutputCall = regexp.MustCompile(`SetOutputFile\(\s*"([^"]*)"`)

// magmaOutput finds the one file that the code writes.
func magmaOutput(code []byte) (string, error) {
	calls := magmaOutputCall.FindAllSubmatch(code, 2)
	if len(calls) != 1 || !safeName(string(calls[0][1])) {
		return "", errors.New("The Magma file must name exactly one output file, without a folder, in SetOutputFile.")
	}
	return string(calls[0][1]), nil
}

// exec runs a script in the job directory of the running container. Values are
// passed as arguments and never become part of the script.
func (b *magmaBridge) exec(ctx context.Context, stdin []byte, limit int, script string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", "-w", "/work/job", b.container, "/bin/sh", "-c", script, "sh"}, args...)...)
	out := &bounded{max: limit}
	cmd.Stdin, cmd.Stdout = bytes.NewReader(stdin), out
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	return out.buf.Bytes(), err
}

// markerFilter passes everything on except marker lines, whose text after the
// marker goes to found. Only what may be the start of a marker is held back, so
// the live output does not lag.
type markerFilter struct {
	out    io.Writer
	marker []byte
	found  func(string)
	mu     sync.Mutex
	held   []byte
}

const markerLine = 1 << 10

func (f *markerFilter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held = append(f.held, p...)
	for {
		at := bytes.Index(f.held, f.marker)
		if at < 0 {
			return len(p), f.pass(len(f.held) - tailOf(f.held, f.marker))
		}
		if err := f.pass(at); err != nil {
			return 0, err
		}
		end := bytes.IndexByte(f.held, '\n')
		if end < 0 {
			if len(f.held) > markerLine {
				f.held = nil // never written by our script
			}
			return len(p), nil
		}
		f.found(string(f.held[len(f.marker):end]))
		f.held = f.held[end+1:]
	}
}

// pass writes out the first n held bytes.
func (f *markerFilter) pass(n int) error {
	if n == 0 {
		return nil
	}
	_, err := f.out.Write(f.held[:n])
	f.held = f.held[n:]
	return err
}

// tailOf is the length of the longest end of b that a marker may start with.
func tailOf(b, marker []byte) int {
	n := min(len(b), len(marker)-1)
	for n > 0 && !bytes.HasPrefix(marker, b[len(b)-n:]) {
		n--
	}
	return n
}

// say adds a line of our own to the transcript.
func (f *markerFilter) say(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fmt.Fprintf(f.out, "Magma: %s\n", text)
}
func (f *markerFilter) flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pass(len(f.held))
}
