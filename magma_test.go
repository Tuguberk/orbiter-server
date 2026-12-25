package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Two Apps on one database and one directory of pipes, like the two processes.
func magmaFixture(t *testing.T) (web, worker *App) {
	t.Helper()
	web = fixture(t)
	dir := t.TempDir()
	web.db.Close()
	path := filepath.Join(dir, "test.db")
	web.open(path)
	t.Cleanup(func() { web.db.Close() })
	worker = &App{dir: dir}
	worker.open(path)
	t.Cleanup(func() { worker.db.Close() })
	web.dir = dir
	web.startMagmaWeb()
	worker.startMagmaWorker()
	return web, worker
}

// shorten sets a protocol interval for one test.
func shorten(t *testing.T, v *time.Duration, d time.Duration) {
	old := *v
	*v = d
	t.Cleanup(func() { *v = old })
}
func addMachine(t *testing.T, a *App, name string) string {
	t.Helper()
	w := httptest.NewRecorder()
	a.magmaAdmin(w, "magma_add", Input{Name: name})
	var v struct{ Token string }
	if json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Token) != 64 {
		t.Fatal(w.Code, w.Body.String())
	}
	return v.Token
}

// ask makes one protocol request without a network.
func ask(a *App, bearer, method, path string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/magma/v1/task"+path, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+bearer)
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	return w
}

// take asks for a task that must be there, and returns "/<id>".
func take(t *testing.T, a *App, bearer, code string) string {
	t.Helper()
	w := ask(a, bearer, "GET", "", nil)
	if w.Code != 200 || w.Body.String() != code || w.Header().Get("X-Time-Limit") != "1800" {
		t.Fatalf("%d %q %v", w.Code, w.Body.String(), w.Header())
	}
	return "/" + w.Header().Get("X-Task-Id")
}

type solved struct {
	answer string
	err    error
}

// request plays a job that needs Magma.
func request(ctx context.Context, worker *App, code string) <-chan solved {
	c := make(chan solved, 1)
	go func() {
		b, err := (&magmaJob{app: worker}).solve(ctx, []byte(code))
		c <- solved{string(b), err}
	}()
	return c
}
func within(t *testing.T, c <-chan solved) solved {
	t.Helper()
	select {
	case s := <-c:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no answer in time")
		return solved{}
	}
}
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never happened: " + what)
		}
	}
}
func waiting(a *App, n int64) func() bool {
	return func() bool {
		return a.one("SELECT COALESCE(SUM(waiting),0) AS n FROM magma_tasks")["n"] == n
	}
}
func expect(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d instead of %d: %s", w.Code, status, w.Body.String())
	}
}

func TestMagmaAdminAndTokens(t *testing.T) {
	a, _ := magmaFixture(t)
	shorten(t, &magmaHold, 10*time.Millisecond)
	admin := login(t, a, a.admin)
	call(t, a, admin, "member", `{"email":"student@example.test","state":"approved","password":"`+testPass+`"}`, 200)
	student := login(t, a, user)
	call(t, a, student, "magma_add", `{"name":"x"}`, 403)
	call(t, a, student, "magma_remove", `{"id":1}`, 403)
	if strings.Contains(call(t, a, student, "dashboard", "", 200).Body.String(), `"magma"`) {
		t.Fatal("machines are shown to a member")
	}
	call(t, a, admin, "magma_add", `{"name":" \n"}`, 400)
	var added struct{ Token string }
	check(json.Unmarshal(call(t, a, admin, "magma_add", `{"name":"Office"}`, 200).Body.Bytes(), &added))
	if len(added.Token) != 64 || a.one("SELECT id FROM magma_clients WHERE hash=?", added.Token) != nil {
		t.Fatal("bad token, or stored in the clear")
	}
	machine := func() map[string]any {
		var d struct{ Magma []map[string]any }
		check(json.Unmarshal(call(t, a, admin, "dashboard", "", 200).Body.Bytes(), &d))
		return d.Magma[0]
	}
	if m := machine(); m["name"] != "Office" || m["connected"] != 0. || m["hash"] != nil {
		t.Fatal(m)
	}
	for _, bad := range []string{"", "x", added.Token[1:], hash(added.Token)} {
		expect(t, ask(a, bad, "GET", "", nil), 401)
		expect(t, ask(a, bad, "GET", "/1", nil), 401)
		expect(t, ask(a, bad, "POST", "/1/result", []byte("x")), 401)
		expect(t, ask(a, bad, "POST", "/1/error", []byte("x")), 401)
	}
	expect(t, ask(a, added.Token, "GET", "", nil), 204)
	if m := machine(); m["connected"] != 1. {
		t.Fatal(m)
	}
	call(t, a, admin, "magma_remove", `{"id":1}`, 200)
	expect(t, ask(a, added.Token, "GET", "", nil), 401)
}

// With a real server and its short timeouts: the held request outlives them,
// a new task wakes it, and a large result passes the usual body limit.
func TestMagmaOverHTTP(t *testing.T) {
	a, worker := magmaFixture(t)
	bearer := addMachine(t, a, "m")
	s := httptest.NewUnstartedServer(a.routes())
	s.Config.ReadTimeout, s.Config.WriteTimeout = 100*time.Millisecond, 150*time.Millisecond
	s.Start()
	defer s.Close()
	send := func(method, path string, body io.Reader) (*http.Response, []byte) {
		t.Helper()
		r, _ := http.NewRequest(method, s.URL+"/magma/v1/task"+path, body)
		r.Header.Set("Authorization", "Bearer "+bearer)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res, b
	}
	shorten(t, &magmaHold, 500*time.Millisecond)
	if res, b := send("GET", "", nil); res.StatusCode != 204 || len(b) != 0 {
		t.Fatal(res.Status)
	}
	magmaHold = 10 * time.Second
	job := make(chan solved, 1)
	go func() {
		time.Sleep(400 * time.Millisecond)
		job <- <-request(context.Background(), worker, "code")
	}()
	start := time.Now()
	res, b := send("GET", "", nil)
	if res.StatusCode != 200 || string(b) != "code" || time.Since(start) > 3*time.Second {
		t.Fatal(res.Status, string(b), time.Since(start))
	}
	id := "/" + res.Header.Get("X-Task-Id")
	if res, _ := send("GET", id, nil); res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	big := strings.Repeat("1 2 3\n", 1<<20)
	slow := io.MultiReader(strings.NewReader(big[:9]), pause(300*time.Millisecond), strings.NewReader(big[9:]))
	if res, _ := send("POST", id+"/result", slow); res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	if got := within(t, job); got.err != nil || got.answer != big {
		t.Fatal(len(got.answer), got.err)
	}
	// A machine that disconnects does not leave its request open.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", s.URL+"/magma/v1/task", nil)
	r.Header.Set("Authorization", "Bearer "+bearer)
	if _, err := http.DefaultClient.Do(r); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	closed := make(chan bool)
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed: // waits for open requests
	case <-time.After(3 * time.Second):
		t.Fatal("the abandoned request is still held")
	}
}

type pause time.Duration

func (p pause) Read([]byte) (int, error) { time.Sleep(time.Duration(p)); return 0, io.EOF }

func TestMagmaAnswersAreStoredAndShared(t *testing.T) {
	a, worker := magmaFixture(t)
	first, second := addMachine(t, a, "a"), addMachine(t, a, "b")
	a.exec("UPDATE magma_clients SET seen=?", now())
	ctx, cancel := context.WithCancel(context.Background())
	one, two := request(ctx, worker, "same"), request(context.Background(), worker, "same")
	eventually(t, "two jobs share a task", waiting(a, 2))
	if n := len(a.list("SELECT id FROM magma_tasks")); n != 1 {
		t.Fatal(n, "tasks")
	}
	id := take(t, a, first, "same")
	// One job is cancelled. The other one still wants the answer.
	cancel()
	if got := within(t, one); !errors.Is(got.err, context.Canceled) {
		t.Fatal(got)
	}
	expect(t, ask(a, first, "GET", id, nil), 200)
	expect(t, ask(a, second, "GET", id, nil), 410)
	expect(t, ask(a, second, "POST", id+"/result", []byte("not mine")), 410)
	expect(t, ask(a, first, "POST", id+"/result", []byte("answer")), 200)
	if got := within(t, two); got.err != nil || got.answer != "answer" {
		t.Fatal(got)
	}
	expect(t, ask(a, first, "POST", id+"/result", []byte("again")), 410)
	eventually(t, "the task is deleted", waiting(a, 0))
	// The stored answer needs no machine.
	a.exec("DELETE FROM magma_clients")
	if got := within(t, request(context.Background(), worker, "same")); got.answer != "answer" {
		t.Fatal(got)
	}
	// Even if another machine computes the same code, the first answer stays.
	third := addMachine(t, a, "c")
	a.exec("INSERT INTO magma_tasks(hash,code) VALUES(?,?)", hash("same"), []byte("same"))
	expect(t, ask(a, third, "POST", take(t, a, third, "same")+"/result", []byte("different")), 200)
	if got := within(t, request(context.Background(), worker, "same")); got.answer != "answer" {
		t.Fatal(got)
	}
	if a.magmaClients()[0]["done"] != int64(1) {
		t.Fatal(a.magmaClients())
	}
}

func TestMagmaCancelledTask(t *testing.T) {
	a, worker := magmaFixture(t)
	bearer := addMachine(t, a, "m")
	a.exec("UPDATE magma_clients SET seen=?", now())
	ctx, cancel := context.WithCancel(context.Background())
	job := request(ctx, worker, "code")
	eventually(t, "a task", waiting(a, 1))
	id := take(t, a, bearer, "code")
	cancel()
	within(t, job)
	expect(t, ask(a, bearer, "GET", id, nil), 410)
	expect(t, ask(a, bearer, "POST", id+"/result", []byte("late")), 410)
	expect(t, ask(a, bearer, "POST", id+"/error", []byte("late")), 410)
	if a.one("SELECT hash FROM magma_answers") != nil {
		t.Fatal("unwanted answer stored")
	}
	// Running out of time while waiting is remembered, being cancelled is not.
	for _, tc := range []struct {
		ctx  func() (context.Context, context.CancelFunc)
		want bool
	}{
		{func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 50*time.Millisecond)
		}, true},
		{func() (context.Context, context.CancelFunc) {
			c, stop := context.WithCancel(context.Background())
			time.AfterFunc(50*time.Millisecond, stop)
			return c, stop
		}, false},
	} {
		ctx, stop := tc.ctx()
		m := &magmaJob{app: worker}
		if _, err := m.solve(ctx, []byte("code")); err == nil || m.cutOff.Load() != tc.want {
			t.Fatal(err, m.cutOff.Load())
		}
		stop()
	}
}

func TestMagmaLostMachine(t *testing.T) {
	a, worker := magmaFixture(t)
	bearer, other := addMachine(t, a, "m"), addMachine(t, a, "n")
	a.exec("UPDATE magma_clients SET seen=?", now())
	job := request(context.Background(), worker, "code")
	eventually(t, "a task", waiting(a, 1))
	// 1. The machine asks for work again, so it has given up.
	id := take(t, a, bearer, "code")
	if again := take(t, a, bearer, "code"); again != id {
		t.Fatal(id, again)
	}
	// 2. It falls silent, and another machine takes over for the last attempt.
	a.exec("UPDATE magma_tasks SET beat=?", now()-magmaSilent-1)
	take(t, a, other, "code")
	expect(t, ask(a, bearer, "GET", id, nil), 410)
	expect(t, ask(a, other, "GET", id, nil), 200)
	// 3. That one is removed. The job is told after three attempts.
	a.magmaAdmin(httptest.NewRecorder(), "magma_remove", Input{ID: 2})
	if got := within(t, job); got.err == nil || !strings.Contains(got.err.Error(), "lost 3 times") {
		t.Fatal(got)
	}
	// A machine that dies while it works, with no other one left.
	shorten(t, &magmaTick, 20*time.Millisecond)
	job = request(context.Background(), worker, "more")
	eventually(t, "a task", waiting(a, 1))
	take(t, a, bearer, "more")
	a.exec("UPDATE magma_clients SET seen=0")
	select {
	case got := <-job:
		t.Fatal("gave up although the task was still alive", got)
	case <-time.After(100 * time.Millisecond):
	}
	a.exec("UPDATE magma_tasks SET beat=0")
	if got := within(t, job); got.err != errNoMagma {
		t.Fatal(got)
	}
}

type brokenWriter struct{ *httptest.ResponseRecorder }

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestMagmaLostResponse(t *testing.T) {
	a, _ := magmaFixture(t)
	bearer := addMachine(t, a, "m")
	a.exec("INSERT INTO magma_tasks(hash,code) VALUES('h',?)", []byte("code"))
	r := httptest.NewRequest("GET", "/magma/v1/task", nil)
	r.Header.Set("Authorization", "Bearer "+bearer)
	for range 5 { // more often than a task may be attempted
		a.routes().ServeHTTP(brokenWriter{httptest.NewRecorder()}, r)
		if a.one("SELECT id FROM magma_tasks WHERE state='queued' AND attempts=0") == nil {
			t.Fatal(a.list("SELECT * FROM magma_tasks"))
		}
	}
	// A request that is already gone takes nothing.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	a.routes().ServeHTTP(httptest.NewRecorder(), r.WithContext(gone))
	if a.one("SELECT id FROM magma_tasks WHERE state='queued'") == nil {
		t.Fatal("task lost")
	}
	take(t, a, bearer, "code")
}

// The old connection of a machine may still look open. New work must go to the
// connection that the machine really listens on.
func TestMagmaNewestRequestWins(t *testing.T) {
	a, worker := magmaFixture(t)
	bearer := addMachine(t, a, "m")
	shorten(t, &magmaHold, 700*time.Millisecond)
	poll := func(n int64) <-chan *httptest.ResponseRecorder {
		c := make(chan *httptest.ResponseRecorder, 1)
		go func() { c <- ask(a, bearer, "GET", "", nil) }()
		eventually(t, "the request is open", func() bool { return a.one("SELECT poll FROM magma_clients")["poll"] == n })
		return c
	}
	old, fresh := poll(1), poll(2)
	job := request(context.Background(), worker, "code")
	expect(t, <-fresh, 200)
	expect(t, <-old, 204)
	expect(t, ask(a, bearer, "POST", "/1/error", []byte("stop")), 200)
	within(t, job)
}

func TestMagmaFailuresAndLimits(t *testing.T) {
	a, worker := magmaFixture(t)
	if got := within(t, request(context.Background(), worker, "code")); got.err != errNoMagma {
		t.Fatal(got)
	}
	bearer := addMachine(t, a, "m")
	a.exec("UPDATE magma_clients SET seen=?", now()-magmaSilent-1)
	if got := within(t, request(context.Background(), worker, "code")); got.err != errNoMagma {
		t.Fatal(got)
	}
	a.exec("UPDATE magma_clients SET seen=?", now())
	for _, tc := range []struct {
		path, body, want string
	}{
		{"/error", "bad\x1b[31m group\nline 2 \xff", "The Magma machine reported: bad[31m group\nline 2 ?"},
		{"/error", strings.Repeat("x", magmaErrorBytes+100), "The Magma machine reported: " + strings.Repeat("x", magmaErrorBytes)},
		{"/result", "", "Magma returned an empty output file."},
	} {
		job := request(context.Background(), worker, "code")
		eventually(t, "a task", waiting(a, 1))
		id := take(t, a, bearer, "code")
		if tc.path == "/result" { // too large first: the task stays with the machine
			expect(t, ask(a, bearer, "POST", id+"/result", make([]byte, magmaAnswerBytes+1)), 413)
			expect(t, ask(a, bearer, "GET", id, nil), 200)
		}
		expect(t, ask(a, bearer, "POST", id+tc.path, []byte(tc.body)), 200)
		if got := within(t, job); got.err == nil || got.err.Error() != tc.want {
			t.Fatalf("%.200v", got)
		}
		eventually(t, "the task is deleted", waiting(a, 0))
	}
	if a.one("SELECT hash FROM magma_answers") != nil {
		t.Fatal("a failure was stored")
	}
}

func TestMagmaStoreIsBounded(t *testing.T) {
	a := fixture(t)
	for i := range 5 {
		a.exec("INSERT INTO magma_answers(hash,used,answer) VALUES(?,?,?)", fmt.Sprint(i), now()-int64(i)*86400*2, make([]byte, 100))
	}
	a.storedMagma("4") // used again, so it is no longer the oldest
	tx, err := a.db.Begin()
	check(err)
	check(trimMagma(tx, 350))
	check(tx.Commit())
	left := ""
	for _, r := range a.list("SELECT hash FROM magma_answers ORDER BY hash") {
		left += r["hash"].(string)
	}
	if left != "014" {
		t.Fatal(left)
	}
}

func TestMagmaMarker(t *testing.T) {
	text := "executing: magma a.magma\n@magma:good:12 a.magma\n@magma:bad:13 b.magma\nhalf @magma:good:14 c d.magma\n@magma:goo\nend @magma:"
	want := "executing: magma a.magma\n@magma:bad:13 b.magma\nhalf @magma:goo\nend @magma:"
	for _, size := range []int{1, 2, 7, len(text)} {
		var out bytes.Buffer
		var found []string
		f := &markerFilter{out: &out, marker: []byte("@magma:good:"), found: func(s string) { found = append(found, s) }}
		for rest := text; rest != ""; {
			n := min(size, len(rest))
			if k, err := f.Write([]byte(rest[:n])); k != n || err != nil {
				t.Fatal(k, err)
			}
			rest = rest[n:]
		}
		f.flush()
		if out.String() != want || strings.Join(found, "|") != "12 a.magma|14 c d.magma" {
			t.Fatalf("size %d: %q %q", size, out.String(), found)
		}
	}
	// Text that cannot start a marker is passed on at once, and a marker
	// without an end does not collect memory.
	var out bytes.Buffer
	f := &markerFilter{out: &out, marker: []byte("@magma:good:"), found: func(string) {}}
	f.Write([]byte("live, no line end"))
	if out.String() != "live, no line end" {
		t.Fatal(out.String())
	}
	f.Write([]byte("@magma:good:" + strings.Repeat("x", 2*markerLine)))
	if len(f.held) != 0 {
		t.Fatal(len(f.held))
	}
}

func TestMagmaOutputName(t *testing.T) {
	for code, want := range map[string]string{
		`x; SetOutputFile("PGGL_2_9_classes_out.txt"); y`: "PGGL_2_9_classes_out.txt",
		`SetOutputFile( "a b.txt" : Overwrite := true);`:  "a b.txt",
		`x`:                                      "",
		`SetOutputFile("../a")`:                  "",
		`SetOutputFile("/etc/x")`:                "",
		`SetOutputFile("")`:                      "",
		`SetOutputFile(".profile")`:              "",
		`SetOutputFile("a"); SetOutputFile("b")`: "",
	} {
		if got, err := magmaOutput([]byte(code)); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v", code, got, err)
		}
	}
}
