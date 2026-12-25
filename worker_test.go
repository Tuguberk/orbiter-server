package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeDocker answers the Orbiter container with an archive and runs the shell
// line `tex` for each pdfLaTeX container. It returns the log of TeX starts.
func fakeDocker(t *testing.T, tex, exit string, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	add := func(name, data string) {
		check(tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), Typeflag: tar.TypeReg}))
		_, err := tw.Write([]byte(data))
		check(err)
	}
	add("exit.txt", exit)
	for _, name := range names {
		add(name, "\\documentclass{article}")
	}
	check(tw.Close())
	check(os.WriteFile(filepath.Join(dir, "result.tar"), archive.Bytes(), 0o600))
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n rm*) ;;\n *orbiter-tex:pilot*) echo start >>'%[1]s/tex.log'; %[2]s ;;\n *) cat '%[1]s/result.tar' ;;\nesac\n", dir, tex)
	check(os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o700))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return filepath.Join(dir, "tex.log")
}

func TestFailedJobStillBuildsPDFs(t *testing.T) {
	const good, bad = "printf %%PDF-1.5", "echo 'Emergency stop' >&2; exit 1"
	const failed = "Orbiter step 2 of 2 exited with status 1. "
	many := []string{"job/a.tex"} // one less than the limit
	for i := len(many) + 1; i < resultFiles; i++ {
		many = append(many, fmt.Sprintf("job/%d.csv", i))
	}
	for _, tc := range []struct {
		name, tex, exit string
		in              []string
		state, note     string
		files, starts   int
	}{
		{"pdf", good, "2 1", []string{"job/a.tex", "job/b.TEX"}, "failed", failed, 4, 2},
		{"has pdf", good, "2 1", []string{"job/a.pdf", "job/a.tex"}, "failed", failed, 2, 0},
		{"cut off", bad, "2 1", []string{"job/a.tex"}, "failed", failed + "No PDF for a.tex (the file may be incomplete because the job failed). ", 1, 1},
		{"last slot", good, "2 1", append(many, "job/z.tex"), "failed", failed + "No PDF for a.tex (report limit). No PDF for z.tex (report limit). ", resultFiles, 0},
		{"one slot", good, "2 1", append(many[:resultFiles-2:resultFiles-2], "job/z.tex"), "failed", failed + "No PDF for z.tex (report limit). ", resultFiles, 1},
		{"omitted", good, "2 1", []string{"job/a.tex", "omitted.txt"}, "failed", failed + fmt.Sprintf("Some results exceeded the %d file / 100 MiB limit. ", resultFiles), 2, 1},
		{"succeeded", good, "2 0", []string{"job/a.tex"}, "succeeded", "", 2, 1},
		{"partial", bad, "2 0", []string{"job/a.tex"}, "partial", "PDF unavailable for a.tex. Check the TeX source or the 100 MiB limit. ", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := fakeDocker(t, tc.tex, tc.exit, tc.in...)
			r := compute(context.Background(), "fake", "orbiter -v 1\norbiter -v 2")
			starts, _ := os.ReadFile(log)
			if r.State != tc.state || r.Note != tc.note || len(r.Files) != tc.files || strings.Count(string(starts), "start") != tc.starts {
				t.Fatalf("%s %q %v, %d TeX starts", r.State, r.Note, inputNames(r.Files), strings.Count(string(starts), "start"))
			}
			// Only a job whose Orbiter steps all worked shows the TeX log.
			if strings.Contains(r.Output, "Emergency stop") != (tc.state == "partial") {
				t.Fatal(r.Output)
			}
		})
	}
}

func TestNoPDFAfterDeadlineOrCancel(t *testing.T) {
	log := fakeDocker(t, "exec sleep 20", "2 1", "job/a.tex", "job/b.tex")
	// The deadline passes during the first PDF build: the step stays the error.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r := compute(ctx, "fake", "orbiter -v 1\norbiter -v 2")
	starts, _ := os.ReadFile(log)
	if r.State != "failed" || r.Note != "Orbiter step 2 of 2 exited with status 1. No PDF for a.tex (time limit). No PDF for b.tex (time limit). " || len(r.Files) != 2 || string(starts) != "start\n" {
		t.Fatalf("%s %q %q", r.State, r.Note, starts)
	}
	// Without a failed step the job itself timed out.
	log = fakeDocker(t, "exec sleep 20", "2 0", "job/a.tex")
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if r = compute(ctx, "fake", "orbiter -v 1\norbiter -v 2"); r.State != "timed_out" || !strings.HasPrefix(r.Note, "Job exceeded") {
		t.Fatalf("%s %q", r.State, r.Note)
	}
	// Already cancelled: no TeX container at all.
	check(os.Remove(log))
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	r = Result{State: "failed", Files: []File{{"a.tex", []byte("\\documentclass{article}")}}}
	addPDFs(ctx, "fake", &r, map[string]bool{}, 0, resultFiles, &strings.Builder{})
	if _, err := os.Stat(log); err == nil || len(r.Files) != 1 || r.State != "failed" {
		t.Fatalf("TeX started after cancel: %+v", r)
	}
}

// The PDF of a failed job reaches the user by e-mail and in a session.
func TestDockerFailedJobDeliversPDF(t *testing.T) {
	if os.Getenv("DOCKER_TEST") != "1" {
		t.Skip("requires Docker")
	}
	a := fixture(t)
	sent := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		check(json.NewDecoder(r.Body).Decode(&body))
		sent <- body
		fmt.Fprint(w, `{"id":"out"}`)
	}))
	defer server.Close()
	a.local, a.api, a.key = false, server.URL, "test"
	code := "orbiter " + report + "\norbiter -not_a_command"
	if reason := a.enqueue(a.admin, "Report", code, 0, "", ""); reason != "" || !a.runOne() {
		t.Fatal(reason)
	}
	row := a.one("SELECT state,note,files,output FROM jobs")
	names := inputNames(decode(row["files"]))
	if row["state"] != "failed" || !strings.HasPrefix(row["note"].(string), "Orbiter step 2 of 2 exited with status") || !slices.Equal(names, []string{"GF_5.tex", "GF_5.pdf"}) {
		t.Fatal(row["state"], row["note"], names)
	}
	a.deliverOne()
	body := <-sent
	attachments, _ := json.Marshal(body["attachments"])
	if !strings.Contains(string(attachments), `"GF_5.pdf"`) || !strings.Contains(string(attachments), `"output.txt"`) {
		t.Fatal("PDF not attached")
	}
	out := row["output"].(string)
	t.Logf("mail:\n%s\nend of transcript:\n%s", body["text"], out[max(0, len(out)-700):])

	session := login(t, a, a.admin)
	call(t, a, session, "ws_new", `{}`, 200)
	raw, _ := json.Marshal(map[string]any{"id": 1, "code": code})
	call(t, a, session, "ws_run", string(raw), 200)
	if !a.runOne() {
		t.Fatal("session run not started")
	}
	var run struct {
		State string
		Files []string
	}
	check(json.Unmarshal(call(t, a, session, "run?id=2", "", 200).Body.Bytes(), &run))
	if run.State != "failed" || !slices.Equal(run.Files, []string{"GF_5.tex", "GF_5.pdf"}) {
		t.Fatalf("%+v", run)
	}
}

// A report that was cut off gives a short note; the Orbiter error stays visible.
func TestDockerCutOffReport(t *testing.T) {
	if os.Getenv("DOCKER_TEST") != "1" {
		t.Skip("requires Docker")
	}
	r := Result{State: "failed", Files: []File{{"cut.tex", []byte("\\documentclass{article}\n\\begin{document}\nHalf a rep")}}}
	var out strings.Builder
	addPDFs(context.Background(), "orbiter-test-"+token(4), &r, map[string]bool{}, 0, resultFiles, &out)
	if r.State != "failed" || len(r.Files) != 1 || !strings.Contains(r.Note, "may be incomplete") || strings.Count(out.String(), "\n") > 3 {
		t.Fatalf("%+v\n%s", r, out.String())
	}
	t.Log(out.String())
}

func init() { jobPrefix = "orbiter-job-" + token(4) + "-" }

// Orbiter's group reports read their drawings with \\input. Such a part is not
// a document of its own and gets no PDF.
func TestDockerReportWithParts(t *testing.T) {
	if os.Getenv("DOCKER_TEST") != "1" {
		t.Skip("requires Docker")
	}
	r := compute(context.Background(), "orbiter-test-"+token(4), `orbiter -v 2 -define Do -draw_options -radius 200 -line_width 0.3 -end
 -define G -linear_group -PGGL 2 9 -end -with G -do -group_theoretic_activity -report Do -end`)
	names := inputNames(r.Files)
	if r.State != "succeeded" || r.Note != "" || !slices.Contains(names, "PGGL_2_9_report.pdf") || !slices.Contains(names, "PGGL_2_9_sims_0.tex") || slices.Contains(names, "PGGL_2_9_sims_0.pdf") {
		t.Fatal(r.State, r.Note, names)
	}
}
