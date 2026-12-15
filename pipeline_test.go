package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const graphPipeline = "orbiter " + graphCmd + "-export_csv -end\norbiter -v 2 -csv_file_select_cols Hamming_3_2.csv _one C0"

func TestPlan(t *testing.T) {
	p, e := parsePipeline("ESTIMATE 10m\n" + reflectionExample)
	if e != nil || p.Estimate != 10*time.Minute || len(p.Steps) != 2 || !slices.Contains(p.Steps[1], "O_1_6_2_orthogonal_reflections_4x4.csv") {
		t.Fatalf("%+v %v", p, e)
	}
	p, e = parsePipeline("orbiter -first 'a b'\n-with X\n---\n-next '$HOME'\n./orbiter.out -last")
	if e != nil || len(p.Steps) != 3 || !slices.Equal(p.Steps[0], []string{"-first", "a b", "-with", "X"}) {
		t.Fatal(p, e)
	}
	script, args := invocation(p.Steps)
	if strings.Contains(script, "$HOME") || args[5] != "$HOME" {
		t.Fatal(args)
	}
	for _, bad := range []string{"---", "ESTIMATE 0m\n" + field, field + "\nESTIMATE 2s", "orbiter -v $(UNKNOWN)", field + "\norbiter \""} {
		if _, err := parsePipeline(bad); err == nil {
			t.Errorf("expected error: %q", bad)
		}
	}
}

func TestDurationPreflight(t *testing.T) {
	a := fixture(t)
	if reason := a.enqueue(a.admin, "Long", "ESTIMATE 11m\n"+field, 0, "", ""); !strings.Contains(reason, "10-minute") || a.runOne() {
		t.Fatal(reason)
	}
	if reason := a.enqueue(a.admin, "Past", field, 0, "", ""); reason != "" {
		t.Fatal(reason)
	}
	p, _ := parsePipeline(field)
	a.exec("UPDATE jobs SET ended=?,state='timed_out'", now())
	a.exec("INSERT INTO timeouts(job,fingerprint) SELECT id,? FROM jobs WHERE title='Past'", p.fingerprint(nil))
	if reason := a.enqueue(a.admin, "Repeat", "orbiter "+field, 0, "", ""); reason != "" || !a.runOne() {
		t.Fatal(reason)
	}
	row := a.one("SELECT state,note FROM jobs WHERE title='Repeat'")
	if row["state"] != "failed" || !strings.Contains(row["note"].(string), "Not started") {
		t.Fatal(row)
	}
	if p.fingerprint(nil) == p.fingerprint([]File{{"a.csv", []byte("x")}}) {
		t.Error("inputs not included")
	}
}

func TestFullTerminal(t *testing.T) {
	a := fixture(t)
	session := login(t, a, a.admin)
	a.exec("INSERT INTO users(email,state,created,password) VALUES(?,'approved',?,?)", user, now(), hashPassword(testPass))
	other := login(t, a, user)
	if reason := a.enqueue(a.admin, "Verbose", field, 0, "", ""); reason != "" {
		t.Fatal(reason)
	}
	log := &transcript{app: a, job: 1}
	full := bytes.Repeat([]byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ\n"), 30000)
	log.Write(full)
	log.flush()
	a.exec("UPDATE jobs SET state='failed',ended=?,output=?", now()-6*86400, log.preview.String())
	a.cleanup()
	j := a.one("SELECT * FROM jobs WHERE id=1")
	_, files := a.terminalMail(j, "", nil)
	if len(files) != 1 || files[0].Name != "output.txt" || !bytes.Equal(full, files[0].Data) || len(j["output"].(string)) != previewBytes {
		t.Fatal("incomplete email log")
	}
	const path = "terminal?id=1"
	call(t, a, other, path, "", 404)
	if !bytes.Equal(call(t, a, session, path, "", 200).Body.Bytes(), full) {
		t.Fatal("incomplete download")
	}
	log.Write(bytes.Repeat([]byte("x"), mailLogBytes))
	log.flush()
	_, files = a.terminalMail(j, "", nil)
	if len(files) != 1 || files[0].Name != "output.txt.gz" {
		t.Fatal("expected compressed terminal")
	}
	gz, err := gzip.NewReader(bytes.NewReader(files[0].Data))
	check(err)
	n, err := io.Copy(io.Discard, gz)
	check(err)
	check(gz.Close())
	if int(n) != len(full)+mailLogBytes {
		t.Fatal(n)
	}
	a.exec("UPDATE jobs SET ended=?", now()-retentionSeconds)
	call(t, a, session, path, "", 404)
	a.cleanup()
	if a.one("SELECT job FROM terminal") != nil {
		t.Fatal("expired log retained")
	}
}

func TestDockerPipeline(t *testing.T) {
	if os.Getenv("DOCKER_TEST") != "1" {
		t.Skip("requires Docker")
	}
	for _, ex := range []struct {
		cmd  string
		want []string
	}{
		{graphPipeline, []string{"Hamming_3_2.csv", "Hamming_3_2_one.csv"}},
		{reflectionExample, []string{"O_1_6_2_orthogonal_reflections_4x4.csv", "O_1_6_2_orthogonal_reflections_6x6.csv", "PGL_4_2_elements.tex", "PGL_4_2_elements.pdf"}},
	} {
		r := compute(context.Background(), "orbiter-test-"+token(4), ex.cmd)
		if r.State != "succeeded" || !strings.Contains(r.Output, "Orbiter step 2") {
			t.Errorf("%s %s %s", r.State, r.Note, r.Output[max(0, len(r.Output)-500):])
		}
		for _, name := range ex.want {
			if !slices.Contains(inputNames(r.Files), name) {
				t.Errorf("missing %s in %v", name, inputNames(r.Files))
			}
		}
	}
	a := fixture(t)
	if reason := a.enqueue(a.admin, "Three steps", field+"\norbiter -not_a_command\norbiter "+tables, 0, "", ""); reason != "" || !a.runOne() {
		t.Fatal(reason)
	}
	row := a.one("SELECT * FROM jobs")
	_, files := a.terminalMail(row, "", nil)
	if row["state"] != "failed" || !strings.Contains(row["note"].(string), "step 2 of 3") || len(files) != 1 {
		t.Fatal(row["note"])
	}
	log := string(files[0].Data)
	if !strings.Contains(log, "The Orbiter session is finished.") || !strings.Contains(log, "unrecognized") || strings.Contains(log, "Orbiter step 3") {
		t.Fatal(log)
	}
}

func TestRejectedLogAttachment(t *testing.T) {
	a := fixture(t)
	if reason := a.enqueue(a.admin, "Verbose", field, 0, "", ""); reason != "" {
		t.Fatal(reason)
	}
	a.exec("UPDATE jobs SET state='failed',output='all console output',delivery='pending',ended=?", now())
	a.local = false
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			Attachments []File
			Text        string
		}
		check(json.NewDecoder(r.Body).Decode(&msg))
		if len(msg.Attachments) > 0 {
			if string(msg.Attachments[0].Data) != "all console output" {
				t.Error("incomplete failure mail")
			}
			w.WriteHeader(413)
			return
		}
		if !strings.Contains(msg.Text, "/?job=1") || !strings.Contains(msg.Text, "download") {
			t.Error("missing link")
		}
		io.WriteString(w, `{"id":"link-only"}`)
	}))
	defer mock.Close()
	a.api = mock.URL
	a.deliverOne()
	if a.one("SELECT id FROM jobs WHERE delivery='sent'") == nil {
		t.Fatal("fallback email missing")
	}
}

func TestLimitsFromEnv(t *testing.T) {
	old := limits
	t.Cleanup(func() { limits = old })
	for k, v := range map[string]string{"WORKER_SLOTS": "3", "JOB_MEMORY_MB": "512", "JOB_CPUS": "0.5", "TEX_MEMORY_MB": "256"} {
		t.Setenv(k, v)
	}
	l, err := loadLimits()
	if err != nil || l.Slots != 3 || l.MemoryMB != 512 || l.TexMB != 256 || l.cpuFlag() != "0.5" || l.cpuQuota() != 50000 {
		t.Fatalf("%+v %v", l, err)
	}
	limits = l
	// The in-container guard must demand exactly these limits.
	if g := supervise(512); !strings.Contains(g, "-le 536870912") || !strings.Contains(g, `"50000 100000"`) {
		t.Fatal(g)
	}
	for _, bad := range [][2]string{{"WORKER_SLOTS", "0"}, {"WORKER_SLOTS", "9"}, {"JOB_MEMORY_MB", "64"}, {"JOB_MEMORY_MB", "4096"}, {"JOB_CPUS", "2"}, {"JOB_CPUS", "x"}} {
		t.Setenv(bad[0], bad[1])
		if _, err := loadLimits(); err == nil {
			t.Errorf("%v accepted", bad)
		}
		t.Setenv(bad[0], map[string]string{"WORKER_SLOTS": "3", "JOB_MEMORY_MB": "512", "JOB_CPUS": "0.5"}[bad[0]])
	}
}

func TestClaimIsFairAcrossSlots(t *testing.T) {
	a := fixture(t)
	for _, u := range []string{"a@example.test", "b@example.test", "c@example.test"} {
		a.exec("INSERT INTO users(email,state,role,created) VALUES(?, 'approved','user',?)", u, now())
	}
	for _, u := range []string{"a@example.test", "a@example.test", "b@example.test", "c@example.test"} {
		a.exec("INSERT INTO jobs(email,state,command) VALUES(?,'queued','x')", u)
	}
	got := map[string]int{}
	for i := 0; i < 4; i++ {
		if j := a.claim(); j != nil {
			got[j["email"].(string)]++
		}
	}
	// Three slots' worth of work: each user holds at most one running job, so
	// the fourth claim (a's second job) must wait.
	if got["a@example.test"] != 1 || got["b@example.test"] != 1 || got["c@example.test"] != 1 {
		t.Fatalf("%v", got)
	}
	a.exec("UPDATE jobs SET state='succeeded' WHERE email='a@example.test' AND state='running'")
	if j := a.claim(); j == nil || j["email"] != "a@example.test" {
		t.Fatalf("a's second job should run once the first ends: %v", j)
	}
}

func TestWakePipes(t *testing.T) {
	dir := t.TempDir()
	poke(dir, "wake") // no pipe yet: must not block or fail
	w := newWaker()
	if err := listen(dir, "wake", w.notify); err != nil {
		t.Fatal(err)
	}
	// An idle slot takes the channel first, then a poke arrives before it sleeps.
	ch := w.C()
	poke(dir, "wake")
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("poke did not wake the waiter")
	}
	// Every idle slot wakes, not just one.
	c1, c2 := w.C(), w.C()
	poke(dir, "wake")
	for _, c := range []<-chan struct{}{c1, c2} {
		select {
		case <-c:
		case <-time.After(2 * time.Second):
			t.Fatal("not all waiters woke")
		}
	}
	// Listening twice on an existing pipe (worker restart) works.
	if err := listen(dir, "wake", func() {}); err != nil {
		t.Fatal(err)
	}
}

func TestEnqueueWakesWorker(t *testing.T) {
	a := fixture(t)
	a.dir = t.TempDir()
	w := newWaker()
	if err := listen(a.dir, "wake", w.notify); err != nil {
		t.Fatal(err)
	}
	a.exec("INSERT INTO users(email,state,created) VALUES('w@example.test','approved',?)", now())
	ch := w.C()
	if msg := a.enqueue("w@example.test", "t", field, 0, "", ""); msg != "" {
		t.Fatal(msg)
	}
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("queuing a job did not wake the worker")
	}
}

// A reply continues from the files of the earlier job, in a real container.
func TestContinuationInContainer(t *testing.T) {
	if os.Getenv("DOCKER_TEST") == "" {
		t.Skip("set DOCKER_TEST=1 to run containers")
	}
	first := compute(context.Background(), "orbiter-test-cont1", "-v 2 -define G -graph -Hamming 3 2 -end\n-with G -do -graph_theoretic_activity -export_csv -end")
	if first.State != "succeeded" {
		t.Fatalf("%+v", first)
	}
	carried, dropped := carryOver(nil, first.Files, nil)
	if len(dropped) != 0 || len(carried) == 0 {
		t.Fatal(carried, dropped)
	}
	second := compute(context.Background(), "orbiter-test-cont2", "-v 2 -csv_file_select_cols Hamming_3_2.csv _one C0", carried...)
	if second.State != "succeeded" || !slices.ContainsFunc(second.Files, func(f File) bool { return f.Name == "Hamming_3_2_one.csv" }) {
		t.Fatalf("%+v %s", second, second.Output)
	}
}
