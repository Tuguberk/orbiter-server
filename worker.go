package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The host deadline covers the entire job, including all processes and TeX.
// Container stdout is reserved for artifacts. stderr carries the live transcript.
// Resource limits for one job. Defaults match the original single-worker setup.
// A test host can run several jobs at once with smaller limits, for example
// WORKER_SLOTS=3 JOB_MEMORY_MB=512 JOB_CPUS=0.5.
type Limits struct {
	Slots    int     `json:"slots"`
	MemoryMB int     `json:"memory_mb"`
	TexMB    int     `json:"tex_mb"`
	CPUs     float64 `json:"cpus"`
	PollSec  int     `json:"-"` // fallback poll while idle
}

var limits = Limits{Slots: 1, MemoryMB: 2048, TexMB: 1024, CPUs: 1, PollSec: int(fallbackPoll / time.Second)}

func loadLimits() (Limits, error) {
	l := limits
	for _, v := range []struct {
		name string
		to   *int
		min  int
		max  int
	}{{"WORKER_SLOTS", &l.Slots, 1, 8}, {"JOB_MEMORY_MB", &l.MemoryMB, 128, 2048}, {"TEX_MEMORY_MB", &l.TexMB, 128, 1024}, {"WORKER_POLL_SECONDS", &l.PollSec, 5, 3600}} {
		if raw := os.Getenv(v.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < v.min || n > v.max {
				return l, fmt.Errorf("%s must be a whole number from %d to %d", v.name, v.min, v.max)
			}
			*v.to = n
		}
	}
	if raw := os.Getenv("JOB_CPUS"); raw != "" {
		c, err := strconv.ParseFloat(raw, 64)
		if err != nil || c < 0.1 || c > 1 {
			return l, errors.New("JOB_CPUS must be a number from 0.1 to 1")
		}
		l.CPUs = c
	}
	return l, nil
}
func (l Limits) cpuFlag() string { return strconv.FormatFloat(l.CPUs, 'f', -1, 64) }
func (l Limits) cpuQuota() int   { return int(math.Round(l.CPUs * 100000)) }

// The script refuses to run if the container was started with weaker limits
// than the ones the host expects.
func supervise(memMB int) string {
	return fmt.Sprintf(`
set -eu
test "$(cat /sys/fs/cgroup/memory.max)" -le %d
test "$(cat /sys/fs/cgroup/pids.max)" -le 64
test "$(cat /sys/fs/cgroup/cpu.max)" = "%d 100000"
`, memMB<<20, limits.cpuQuota())
}

const orbBody = `
mkdir job
cd job
tar --no-same-owner --no-same-permissions -xf -
status=0
step=0
run_step() {
 if test "$status" -ne 0; then return 0; fi
 step=$((step+1))
 printf '\n=== Orbiter step %s ===\n' "$step" >&2
 repeats=0
 while :; do
  status=0
  rm -f /tmp/magma.new
  stdbuf -oL -eL /usr/local/bin/orbiter "$@" </dev/null >&2 || status=$?
  # Some Orbiter functions stop after calling Magma and expect to be run again,
  # when the output file exists. Every repeat needs a new answer.
  if test "$status" -eq 0 || ! test -e /tmp/magma.new || test "$repeats" -ge 20; then break; fi
  repeats=$((repeats+1))
  printf '\n=== Magma has answered. Running step %s again ===\n' "$step" >&2
 done
 printf '\n=== Step %s exited with status %s ===\n' "$step" "$status" >&2
}
`

// Generate only positional references. Student strings remain separate argv
// values, never part of shell source, even for an empty or quoted argument.
func invocation(steps [][]string) (string, []string) { return invocationN(steps, resultFiles) }
func invocationN(steps [][]string, limit int) (string, []string) {
	var script strings.Builder
	script.WriteString(supervise(limits.MemoryMB) + orbBody)
	var args []string
	for _, step := range steps {
		script.WriteString("run_step")
		for _, arg := range step {
			args = append(args, arg)
			fmt.Fprintf(&script, " \"${%d}\"", len(args))
		}
		script.WriteByte('\n')
	}
	script.WriteString(strings.NewReplacer("@LIMIT@", strconv.Itoa(limit+1), "@BYTES@", strconv.Itoa(resultBytes)).Replace(collectScript))
	return script.String(), args
}

const collectScript = `
cd ..
printf '%s %s\n' "$step" "$status" >exit.txt
set -- exit.txt
remaining=@BYTES@
for f in job/*; do
 test -f "$f" && ! test -L "$f" || continue
 case "$f" in *.cpp|*.o|*.aux|*.log) continue ;; esac
 test "$(stat -c %Y -- "$f")" != 0 || continue
 size=$(stat -c %s -- "$f")
 if test "$size" -gt "$remaining" || test "$#" -ge @LIMIT@; then
   echo omitted >omitted.txt
   test "$#" -lt @LIMIT@ || break
   continue
 fi
 remaining=$((remaining-size))
 set -- "$@" "$f"
done
if test -f omitted.txt; then set -- "$@" omitted.txt; fi
tar -cf - -- "$@"
`
const texBody = `
mkdir job
cd job
tar --no-same-owner --no-same-permissions -xf -
cp -- "$1" orbiter-main.tex
# pdfLaTeX is noisy (font paths wrapped at 79 columns). Keep its log out of the
# transcript unless it fails, and show only the summary line on success.
if pdflatex -no-shell-escape -interaction=nonstopmode -halt-on-error orbiter-main.tex >texlog.txt 2>&1; then
 grep -a '^Output written on orbiter-main.pdf' texlog.txt >&2 || true
else
 code=$?
 echo "pdfLaTeX failed. End of its log:" >&2
 tail -n 40 texlog.txt >&2
 exit "$code"
fi
cat orbiter-main.pdf
`

// The image with Orbiter. Tests may choose another one.
var engineImage = "orbiter-engine:pilot"

type bounded struct {
	buf bytes.Buffer
	max int
}

func (b *bounded) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.max {
		return 0, errors.New("output limit exceeded")
	}
	return b.buf.Write(p)
}

// container runs the steps, or, when tex names a file of the input archive,
// compiles that file to PDF.
func container(ctx context.Context, name, tex string, input []byte, steps [][]string, limit int, terminal io.Writer) ([]byte, error) {
	memMB := limits.MemoryMB
	image, script, args := engineImage, "", []string(nil)
	if tex != "" {
		image, memMB = "orbiter-tex:pilot", limits.TexMB
		script, args = supervise(memMB)+texBody, []string{tex}
	} else {
		script, args = invocationN(steps, limit)
	}
	nonce := "" // without one the magma script in the container just says no
	if magma := magmaFrom(ctx); magma != nil && tex == "" {
		bridge := magma.bridge(ctx, name, terminal)
		defer bridge.close()
		nonce, terminal = bridge.nonce, bridge.stderr
	}
	mem := strconv.Itoa(memMB) + "m"
	workMB := min(240, memMB/2)
	opts := []string{"run", "--rm", "-i", "--name", name, "--pull=never", "--network=none", "--read-only", "--user=65534:65534", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=64", "--cpus=" + limits.cpuFlag(), "--memory=" + mem, "--memory-swap=" + mem, "--ulimit=cpu=" + strconv.Itoa(jobMinutes*60) + ":" + strconv.Itoa(jobMinutes*60+1), "--ulimit=fsize=" + strconv.Itoa(resultBytes+8<<20) + ":" + strconv.Itoa(resultBytes+8<<20), "--log-driver=none", "--tmpfs=/work:rw,mode=1777,noexec,nosuid,nodev,size=" + strconv.Itoa(workMB) + "m", "--tmpfs=/tmp:rw,mode=1777,noexec,nosuid,nodev,size=16m", "-e", "HOME=/tmp", "-e", "MAGMA_NONCE=" + nonce, "-e", "openin_any=p", "-e", "openout_any=p", "-w", "/work", image, "/bin/sh", "-c", script, "run"}
	cmd := exec.CommandContext(ctx, "docker", append(opts, args...)...)
	cmd.Stdin = bytes.NewReader(input)
	out := &bounded{max: resultBytes + 4<<20}
	cmd.Stdout = out
	cmd.Stderr = terminal
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err != nil {
		remove(name)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 137 {
			return nil, fmt.Errorf("CPU or memory limit reached (%d MiB, %s CPU per job)", memMB, limits.cpuFlag())
		}
	}
	return out.buf.Bytes(), err
}

func remove(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exec.CommandContext(ctx, "docker", "rm", "-f", name).Run()
}

type Result struct {
	State, Note, Output string
	Files               []File
}

func compute(ctx context.Context, name, command string, inputs ...File) Result {
	plan, err := parsePipeline(command, inputs...)
	if err != nil {
		return Result{State: "failed", Note: err.Error()}
	}
	var terminal strings.Builder
	r := execute(ctx, name, plan, &terminal, inputs...)
	r.Output = terminal.String()
	return r
}

// One report of a group already comes with 17 files, so this is generous. What
// an e-mail cannot carry stays in the portal.
const resultFiles = 50

func execute(ctx context.Context, name string, plan pipeline, terminal io.Writer, inputs ...File) Result {
	return executeN(ctx, name, plan, terminal, resultFiles, inputs...)
}
func executeN(ctx context.Context, name string, plan pipeline, terminal io.Writer, limit int, inputs ...File) (r Result) {
	r.State = "failed"
	ctx, cancel := context.WithTimeout(ctx, jobTimeout)
	defer cancel()
	step, status := 0, -1
	defer func() {
		// A step that failed in time stays the reported error, even when the
		// deadline passes during the PDF builds after it.
		if status <= 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			r.State = "timed_out"
			r.Note = fmt.Sprintf("Job exceeded the shared %d-minute limit.", jobMinutes)
		}
	}()
	input, err := inputArchive(inputs)
	if err != nil {
		r.Note = err.Error()
		return r
	}
	raw, e := container(ctx, name, "", input, plan.Steps, limit, terminal)
	if e != nil {
		r.Note = "Orbiter sandbox stopped. Check the image and resource limits. " + e.Error()
		return r
	}
	tr := tar.NewReader(bytes.NewReader(raw))
	size := 0
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || h.Typeflag != tar.TypeReg || h.Size < 0 {
			r.Note = "Invalid result archive"
			return r
		}
		if h.Name == "exit.txt" {
			if _, err := fmt.Fscan(tr, &step, &status); err != nil {
				r.Note = "Invalid exit status"
				return r
			}
			continue
		}
		if h.Name == "omitted.txt" {
			r.Note += fmt.Sprintf("Some results exceeded the %d file / %d MiB limit. ", limit, resultBytes>>20)
			continue
		}
		filename, ok := strings.CutPrefix(h.Name, "job/")
		if !ok || !safeName(filename) || seen[filename] {
			r.Note += "Skipped invalid or duplicate filename. "
			continue
		}
		if h.Size > int64(resultBytes-size) || len(r.Files) >= limit {
			r.Note += "Skipped " + h.Name + " (attachment limit). "
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			r.Note = "Incomplete output"
			return r
		}
		size += len(b)
		seen[filename] = true
		r.Files = append(r.Files, File{filename, b})
	}
	if step < 1 || step > len(plan.Steps) || status < 0 || status == 0 && step != len(plan.Steps) {
		r.Note += "Incomplete job status."
		return r
	}
	if status != 0 {
		r.Note = fmt.Sprintf("Orbiter step %d of %d exited with status %d. ", step, len(plan.Steps), status) + r.Note
		addPDFs(ctx, name, &r, seen, size, limit, terminal)
		return r
	}
	r.State = "succeeded"
	addPDFs(ctx, name, &r, seen, size, limit, terminal)
	if r.Note != "" {
		r.State = "partial"
	}
	return r
}

// A .tex without a document class is a part that a report reads with \\input.
var texDocument = regexp.MustCompile(`(?m)^[^%\n]*\\document(?:class|style)\b`)

// texArchive packs a report with the files it may include: drawings and tables
// that Orbiter wrote next to it.
func texArchive(main File, all []File) ([]byte, error) {
	files, size := []File{main}, len(main.Data)
	for _, f := range all {
		switch strings.ToLower(path.Ext(f.Name)) {
		case ".tex", ".sty", ".cls", ".png", ".jpg", ".jpeg", ".pdf":
			if f.Name != main.Name && size+len(f.Data) <= texInputLimit {
				files = append(files, f)
				size += len(f.Data)
			}
		}
	}
	return archive(files, max(texInputLimit, len(main.Data)))
}

// addPDFs compiles every result .tex that has no PDF yet. It adds files and
// notes but never changes the state. A .tex of a failed job may be cut off, so
// there a TeX error is one line and its log does not bury the Orbiter error.
func addPDFs(ctx context.Context, name string, r *Result, seen map[string]bool, size, limit int, terminal io.Writer) {
	for _, f := range r.Files {
		if !strings.EqualFold(path.Ext(f.Name), ".tex") || !texDocument.Match(f.Data) {
			continue
		}
		pdfName := strings.TrimSuffix(f.Name, path.Ext(f.Name)) + ".pdf"
		if seen[pdfName] {
			continue
		}
		if len(r.Files) >= limit {
			r.Note += "No PDF for " + f.Name + " (report limit). "
			continue
		}
		if ctx.Err() != nil {
			r.Note += "No PDF for " + f.Name + " (time limit). "
			continue
		}
		fmt.Fprintf(terminal, "\n=== pdfLaTeX: %s ===\n", f.Name)
		var texLog bytes.Buffer
		input, e := texArchive(f, r.Files)
		check(e)
		pdf, e := container(ctx, name, f.Name, input, nil, 0, &texLog)
		if r.State == "failed" && (e != nil || !bytes.HasPrefix(pdf, []byte("%PDF-"))) {
			note := "No PDF for " + f.Name + " (the file may be incomplete because the job failed). "
			if ctx.Err() != nil {
				note = "No PDF for " + f.Name + " (time limit). "
			}
			fmt.Fprintln(terminal, note)
			r.Note += note
			continue
		}
		terminal.Write(texLog.Bytes())
		if e != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) || size+len(pdf) > resultBytes {
			r.Note += "PDF unavailable for " + f.Name + ". Check the TeX source or the " + strconv.Itoa(resultBytes>>20) + " MiB limit. "
		} else {
			r.Files = append(r.Files, File{pdfName, pdf})
			size += len(pdf)
			seen[pdfName] = true
		}
	}
}

// A variable so that test runs on one machine do not share container names.
var jobPrefix = "orbiter-job-"

func jobName(id int64) string { return jobPrefix + strconv.FormatInt(id, 10) }
func (a *App) work() {
	for _, job := range a.list("SELECT id FROM jobs WHERE state='running'") {
		remove(jobName(job["id"].(int64)))
	}
	a.exec("UPDATE jobs SET state='failed',note='Worker restarted',ended=?,delivery=CASE WHEN ws IS NULL THEN 'pending' ELSE 'skipped' END WHERE state='running'", now())
	if raw, err := json.Marshal(limits); err == nil {
		a.exec("UPDATE settings SET worker_limits=?", string(raw))
	}
	go func() {
		for {
			a.exec("UPDATE settings SET worker_seen=?", now())
			time.Sleep(heartbeatEvery)
		}
	}()
	a.workWake = newWaker()
	if err := listen(a.dir, "wake", a.workWake.notify); err != nil {
		log.Printf("Wake pipe unavailable, polling every %d s: %v", limits.PollSec, err)
	}
	a.startMagmaWorker()
	log.Printf("Worker ready: %d slot(s), %d MiB and %s CPU per job, idle poll %d s", limits.Slots, limits.MemoryMB, limits.cpuFlag(), limits.PollSec)
	a.wakeDeliver() // results of jobs that were interrupted by a restart
	for i := 1; i < limits.Slots; i++ {
		go a.loop()
	}
	a.loop()
}

// loop runs jobs back to back and otherwise sleeps until it is poked. The wake
// channel is taken before looking for work so that no poke can slip through.
func (a *App) loop() {
	for {
		wake := a.workWake.C()
		if a.runOne() {
			a.workWake.notify() // a finished job can unblock another slot's user
			continue
		}
		select {
		case <-wake:
		case <-time.After(time.Duration(limits.PollSec) * time.Second):
		}
	}
}

// claim takes the next queued job. Users are served in the order of their last
// start, and a user never has two jobs running at once, so several slots cannot
// all be taken by one person.
func (a *App) claim() map[string]any {
	return a.one(`UPDATE jobs SET state='running',started=? WHERE id=(
 SELECT j.id FROM jobs j JOIN users u USING(email) WHERE j.state='queued' AND u.state='approved'
 AND (SELECT paused FROM settings)=0
 AND NOT EXISTS (SELECT 1 FROM jobs r WHERE r.email=j.email AND r.state='running') ORDER BY COALESCE((SELECT MAX(started) FROM jobs WHERE email=j.email),0),j.id LIMIT 1
 ) AND state='queued' RETURNING id,command,email,ws,note`, now())
}
func (a *App) runOne() bool {
	j := a.claim()
	if j == nil {
		return false
	}
	id := j["id"].(int64)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan Result, 1)
	live := j["ws"] != nil
	var t *transcript
	inputs := a.jobInputs(id)
	magma := &magmaJob{app: a}
	plan, err := parsePipeline(j["command"].(string), inputs...)
	key := plan.fingerprint(inputs)
	switch {
	case err != nil:
		done <- Result{State: "failed", Note: err.Error()}
	case a.one("SELECT id FROM timeouts JOIN jobs ON jobs.id=timeouts.job WHERE email=? AND fingerprint=? AND state='timed_out' AND ended>? LIMIT 1", j["email"], key, now()-retentionSeconds) != nil:
		done <- Result{State: "failed", Note: "Not started. The same commands and inputs exceeded the time limit in the last 7 days. Reduce the workload before retrying."}
	default:
		t = &transcript{app: a, job: id}
		if n, _ := j["note"].(string); n != "" {
			fmt.Fprintf(t, "%s\n", n)
		}
		go func() {
			r := execute(magma.attach(ctx), jobName(id), plan, t, inputs...)
			t.flush()
			r.Output = t.preview.String()
			done <- r
		}()
	}
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if live && t != nil {
				t.pushLive()
			}
			if a.one("SELECT id FROM jobs WHERE id=? AND state='running'", id) == nil {
				cancel()
				<-done
				return true
			}
		case r := <-done:
			b, e := json.Marshal(r.Files)
			check(e)
			a.exec("UPDATE jobs SET state=?,note=?,output=?,files=?,ended=?,delivery=CASE WHEN ws IS NULL THEN 'pending' ELSE 'skipped' END WHERE id=? AND state='running'", r.State, r.Note, r.Output, b, now(), id)
			if r.State == "timed_out" && !magma.cutOff.Load() { // waiting for Magma says nothing about the workload
				a.exec("INSERT INTO timeouts(job,fingerprint) SELECT id,? FROM jobs WHERE id=? AND state='timed_out'", key, id)
			}
			log.Print(fmt.Sprintf("Job #%d %s", id, r.State))
			if !live {
				a.wakeDeliver()
			}
			return true
		}
	}
}
