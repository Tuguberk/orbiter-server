package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const field = "-v 3 -define F -finite_field -q 5 -end"
const activity = field + " -with F -do -finite_field_activity "
const report = activity + "-cheat_sheet_GF -end"
const tables = activity + "-export_tables -end"
const user = "student@example.test"
const testPass = "correct horse battery"

func fixture(t *testing.T) *App {
	t.Helper()
	a := &App{origin: "https://orbiter.example.org", inbox: "orbiter@orbiter.example.org", admin: "admin@example.test", adminPass: testPass, local: true}
	a.open(filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() { a.db.Close() })
	return a
}
func call(t *testing.T, a *App, session *http.Cookie, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	method := "POST"
	if body == "" {
		method = "GET"
	}
	r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
	r.Header.Set("Origin", a.origin)
	r.Header.Set("Content-Type", "application/json")
	if session != nil {
		r.AddCookie(session)
	}
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s status %d: %s", path, w.Code, w.Body.String())
	}
	return w
}
func login(t *testing.T, a *App, email string) *http.Cookie {
	b := fmt.Sprintf(`{"email":%q,"password":%q}`, email, testPass)
	return call(t, a, nil, "login", b, 200).Result().Cookies()[0]
}
func TestPortal(t *testing.T) {
	a := fixture(t)
	admin := login(t, a, a.admin)
	call(t, a, admin, "member", `{"email":"student@example.test","state":"approved"}`, 400)
	call(t, a, admin, "member", `{"email":"student@example.test","state":"approved","password":"short"}`, 400)
	call(t, a, nil, "login", `{"email":"student@example.test","password":"correct horse battery"}`, 401)
	call(t, a, admin, "member", `{"email":"student@example.test","state":"approved","password":"`+testPass+`"}`, 200)
	s := login(t, a, user)
	call(t, a, s, "member", `{"email":"student@example.test","state":"approved"}`, 403)
	call(t, a, nil, "login", `{"email":"student@example.test","password":"wrong password"}`, 401)
	call(t, a, nil, "login", `{"email":"nobody@example.test","password":"`+testPass+`"}`, 401)
	call(t, a, s, "pause", "{}", 403)
	if strings.Contains(call(t, a, s, "dashboard", "", 200).Body.String(), `"secret"`) {
		t.Fatal("unexpected personal key")
	}
	call(t, a, s, "rotate", "{}", 404)
	if msg := a.enqueue(user, "Report", report, 0, "x", "mid"); msg != "" {
		t.Fatal(msg)
	}
	call(t, a, admin, "member", `{"email":"other@example.test","state":"approved","password":"`+testPass+`"}`, 200)
	other := login(t, a, "other@example.test")
	call(t, a, other, "job?id=1", "", 404)
	call(t, a, other, "file?id=1&name=GF_5.pdf", "", 404)
	call(t, a, other, "action", `{"id":1,"action":"cancel"}`, 404)
	call(t, a, s, "action", `{"id":1,"action":"cancel"}`, 200)
	call(t, a, s, "action", `{"id":1,"action":"rerun"}`, 200)
	call(t, a, admin, "pause", "{}", 200)
	if a.runOne() {
		t.Fatal("paused queue ran")
	}
	call(t, a, admin, "member", `{"email":"student@example.test","state":"blocked"}`, 200)
	call(t, a, s, "job?id=2", "", 403)
	if len(a.list("SELECT id FROM jobs WHERE state='cancelled'")) != 2 {
		t.Fatal("active job after block")
	}
}
func TestApprovedSenderOnly(t *testing.T) {
	a := fixture(t)
	for _, state := range []string{"unregistered", "pending", "blocked", "rejected", "approved"} {
		if state != "unregistered" {
			a.exec("INSERT INTO users(email,state,created) VALUES(?,?,?) ON CONFLICT(email) DO UPDATE SET state=excluded.state", user, state, now())
		}
		m := Mail{ID: state, From: "Student <STUDENT@example.test>", To: []string{a.inbox}, Subject: "Graph", Text: "Hi\nBEGIN ORBITER\n" + graphPipeline + "\nEND ORBITER\nThanks"}
		if state != "approved" {
			// Even attachments must be ignored before any request to Resend.
			m.Attachments = []json.RawMessage{json.RawMessage(`{"id":"csv"}`)}
		}
		if err := a.ingest(m); err != nil {
			t.Fatal(state, err)
		}
		if state != "approved" {
			if a.one("SELECT id FROM jobs") != nil || a.one("SELECT id FROM receipts") != nil {
				t.Fatal("unexpected intake for", state)
			}
		} else if a.one("SELECT id FROM jobs WHERE email=? AND state='queued' AND command=?", user, graphPipeline) == nil {
			t.Fatal("approved sender did not queue the commands")
		}
	}
}

func TestRemovePersonalKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migration.db")
	a := &App{}
	a.open(path)
	a.exec("ALTER TABLE users ADD COLUMN secret TEXT NOT NULL")
	a.exec("INSERT INTO users(email,state,created,secret) VALUES(?,'approved',?,'old-key')", user, now())
	a.exec("INSERT INTO jobs(email,state,command) VALUES(?,'queued',?)", user, field)
	check(a.db.Close())
	a.open(path)
	defer a.db.Close()
	if a.one("SELECT name FROM pragma_table_info('users') WHERE name='secret'") != nil || a.one("SELECT id FROM jobs JOIN users USING(email) WHERE email=? AND users.state='approved' AND command=?", user, field) == nil || a.one("PRAGMA foreign_key_check") != nil {
		t.Fatal("invalid schema after migration")
	}
}

func TestOptionalSubject(t *testing.T) {
	for _, tc := range []struct{ subject, want string }{
		{"GF(5) raporu", "GF(5) raporu"},
		{"", "Orbiter computation"},
		{"   ", "Orbiter computation"},
		{"[Orbiter] GF(5) raporu", "GF(5) raporu"},
		{"[Orbiter]", "Orbiter computation"},
	} {
		t.Run(tc.subject, func(t *testing.T) {
			a := fixture(t)
			m := Mail{ID: "subject", From: a.admin, To: []string{a.inbox}, Subject: tc.subject, Text: "BEGIN ORBITER\n" + field + "\nEND ORBITER"}
			if err := a.ingest(m); err != nil {
				t.Fatal(err)
			}
			job := a.one("SELECT title FROM jobs WHERE state='queued'")
			if job["title"] != tc.want {
				t.Fatalf("got %v, want %q", job["title"], tc.want)
			}
		})
	}
}

func TestIntake(t *testing.T) {
	a := fixture(t)
	a.exec("INSERT INTO users(email,state,created) VALUES(?,'approved',?)", user, now())
	msg := Mail{ID: "a", From: user, To: []string{a.inbox}, Subject: "[Orbiter] Field", Text: "BEGIN ORBITER\r\n" + tables + "\r\nEND ORBITER"}
	for i, m := range []Mail{{From: "someone@example.test", Text: msg.Text}, {From: user, Text: "BEGIN ORBITER bad\n" + field + "\nEND ORBITER"}, {From: user, Text: msg.Text + msg.Text}, {From: user, Text: msg.Text, Headers: map[string]string{"Auto-Submitted": "auto-replied"}}} {
		m.ID = fmt.Sprint(i)
		m.To = msg.To
		m.Subject = msg.Subject
		a.ingest(m)
	}
	if len(a.list("SELECT id FROM jobs")) > 0 {
		t.Fatal("invalid mail accepted")
	}
	a.ingest(msg)
	a.ingest(msg)
	if len(a.list("SELECT id FROM jobs")) != 1 {
		t.Fatal("expected one job")
	}
	if a.enqueue(user, "second", report, 0, "", "") != "" || a.enqueue(user, "third", report, 0, "", "") == "" {
		t.Fatal("quota")
	}
	for _, cmd := range []string{"", "orbiter.out", "a\x00b", "orbiter \"unfinished"} {
		if _, err := orbiterArgs(cmd); err == nil {
			t.Fatal(cmd)
		}
	}
}
func TestResend(t *testing.T) {
	a := fixture(t)
	a.local = false
	secret := []byte("local-test-signature-key")
	a.secret = "whsec_" + base64.StdEncoding.EncodeToString(secret)
	a.key = "test"
	a.exec("INSERT INTO users(email,state,created) VALUES(?,'approved',?)", user, now())
	sent := make(chan map[string]any, 1)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing api key")
		}
		switch r.URL.Path {
		case "/emails/receiving/ref":
			fmt.Fprintf(w, `{"id":"ref","from":"Student <student@example.test>","to":[%q],"message_id":"id","text":%q,"headers":{"reply-to":"another@example.test"}}`, a.inbox, "BEGIN ORBITER\n"+tables+"\nEND ORBITER")
		case "/emails":
			if r.Header.Get("Idempotency-Key") == "" {
				t.Error("no idempotency key")
			}
			var body map[string]any
			check(json.NewDecoder(r.Body).Decode(&body))
			sent <- body
			fmt.Fprint(w, `{"id":"out"}`)
		default:
			t.Error("unexpected path")
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	a.api = mock.URL
	payload := `{"type":"email.received","data":{"email_id":"ref"}}`
	for i, code := range []int{401, 401, 204, 204} {
		r := httptest.NewRequest("POST", "/webhooks/resend", strings.NewReader(payload))
		ts := fmt.Sprint(now())
		if i == 1 {
			ts = "1"
		}
		r.Header.Set("svix-timestamp", ts)
		r.Header.Set("svix-id", "event")
		if i > 0 {
			mac := hmac.New(sha256.New, secret)
			fmt.Fprint(mac, "event."+ts+"."+payload)
			r.Header.Set("svix-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		}
		w := httptest.NewRecorder()
		a.routes().ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("webhook %d", w.Code)
		}
	}
	if len(a.list("SELECT id FROM jobs")) != 1 {
		t.Fatal("webhook duplication")
	}
	if os.Getenv("DOCKER_TEST") == "1" {
		a.runOne()
	} else {
		raw, _ := json.Marshal([]File{{"test.csv", []byte("1,2")}})
		a.exec("UPDATE jobs SET state='succeeded',ended=?,delivery='pending',files=?", now(), raw)
	}
	a.deliverOne()
	select {
	case body := <-sent:
		if body["to"].([]any)[0] != user || body["attachments"] == nil {
			t.Fatalf("invalid delivery: %v", body["subject"])
		}
	default:
		t.Fatal("no result")
	}
	a.exec("UPDATE jobs SET ended=?", now()-retentionSeconds-1)
	a.cleanup()
	if a.one("SELECT id FROM jobs WHERE files IS NOT NULL OR command!=''") != nil {
		t.Error("retention")
	}
}
func TestDocker(t *testing.T) {
	if os.Getenv("DOCKER_TEST") != "1" {
		t.Skip("make integration requires both images")
	}
	for _, c := range []string{field, report, tables} {
		r := compute(context.Background(), "orbiter-test-"+token(4), c)
		if r.State != "succeeded" {
			t.Fatalf("%s %s %s", c, r.State, r.Note)
		}
		if !strings.Contains(r.Output, "The Orbiter session is finished") {
			t.Fatal("no console output")
		}
		if c == report && (len(r.Files) != 2 || r.Files[1].Name != "GF_5.pdf") {
			t.Fatal("missing report")
		}
		if c == tables {
			if len(r.Files) != 4 {
				t.Fatal("missing tables")
			}
			cells := 0
			for _, f := range r.Files {
				if f.Name != "GF_q5_table_add.csv" && f.Name != "GF_q5_table_mul.csv" {
					continue
				}
				reader := csv.NewReader(strings.NewReader(string(f.Data)))
				reader.FieldsPerRecord = -1
				rows, e := reader.ReadAll()
				check(e)
				for i := 0; i < 5; i++ {
					for j := 0; j < 5; j++ {
						n := i + j
						if strings.Contains(f.Name, "mul") {
							n = i * j
						}
						if rows[i+1][j+1] != fmt.Sprint(n%5) {
							t.Fatal("invalid cell")
						}
						cells++
					}
				}
			}
			if cells != 50 {
				t.Fatal("missing addition or multiplication output")
			}
		}
		t.Logf("%s -> %d files, %d output bytes", c, len(r.Files), len(r.Output))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if r := compute(ctx, "orbiter-test-"+token(4), field); r.State != "timed_out" {
		t.Error("expected timeout")
	}
}

func TestOwnerDownloadsAndExpiry(t *testing.T) {
	a := fixture(t)
	s := login(t, a, a.admin)
	if msg := a.enqueue(a.admin, "Tables", tables, 0, "", ""); msg != "" {
		t.Fatal(msg)
	}
	b, _ := json.Marshal([]File{{"GF_5.csv", []byte("a,b")}})
	a.exec("UPDATE jobs SET files=?,ended=?,state='succeeded',delivery='sent'", b, now())
	const path = "file?id=1&name=GF_5.csv"
	if w := call(t, a, s, path, "", 200); w.Body.String() != "a,b" {
		t.Fatal("wrong file")
	}
	call(t, a, s, "file?id=1&name=unknown", "", 404)
	a.exec("UPDATE jobs SET ended=?", now()-6*86400)
	a.cleanup()
	call(t, a, s, path, "", 200)
	a.exec("UPDATE jobs SET ended=?", now()-retentionSeconds)
	call(t, a, s, path, "", 404)
	a.cleanup()
	call(t, a, s, path, "", 404)
	call(t, a, s, "action", `{"id":1,"action":"rerun"}`, 409)
	call(t, a, s, "logout", "{}", 200)
	call(t, a, s, "job?id=1", "", 401)
}
func TestRetryWithoutComputing(t *testing.T) {
	a := fixture(t)
	a.local = false
	if msg := a.enqueue(a.admin, "Tables", tables, 0, "", ""); msg != "" {
		t.Fatal(msg)
	}
	a.exec("UPDATE jobs SET ended=?,state='succeeded',delivery='pending'", now())
	keys := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("Idempotency-Key")
		if len(keys) == 1 {
			http.Error(w, "unavailable", 503)
			return
		}
		fmt.Fprint(w, `{"id":"delivered"}`)
	}))
	defer server.Close()
	a.api = server.URL
	a.deliverOne()
	if a.one("SELECT id FROM jobs WHERE state='succeeded' AND delivery='pending' AND attempts=1 AND retry>?", now()) == nil {
		t.Fatal("missing retry")
	}
	a.exec("UPDATE jobs SET retry=0")
	a.deliverOne()
	if len(keys) != 2 || <-keys != <-keys || a.one("SELECT id FROM jobs WHERE delivery='sent'") == nil {
		t.Fatal("retry did not reuse idempotency key")
	}
}
func TestSignupLimitsAndOrigin(t *testing.T) {
	a := fixture(t)
	for i := 0; i < 10; i++ {
		call(t, a, nil, "login", `{"email":"test@example.test","password":"wrong password"}`, 401)
	}
	call(t, a, nil, "login", `{"email":"test@example.test","password":"wrong password"}`, 429)
	r := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"email":"student@example.test","password":"x"}`))
	r.Header.Set("Origin", "https://example.org")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("unexpected origin accepted")
	}
}

func TestSupportedReports(t *testing.T) {
	if os.Getenv("ALL_FIELDS") != "1" {
		t.Skip("set ALL_FIELDS=1 to check every field order")
	}
	for _, q := range strings.Fields("2 3 4 5 7 8 9 11 13 16 17 19 23 25 27 29 31") {
		t.Run("GF"+q, func(t *testing.T) {
			for _, cmd := range []string{tables, report} {
				result := compute(context.Background(), "orbiter-test-"+token(4), strings.Replace(cmd, "-q 5", "-q "+q, 1))
				if result.State != "succeeded" {
					t.Errorf("%s: %s %s", cmd, result.State, result.Note)
				}
			}
		})
	}
}
func TestRoles(t *testing.T) {
	a := fixture(t)
	owner := login(t, a, a.admin)
	pw := `,"password":"` + testPass + `"`
	call(t, a, owner, "member", `{"email":"second@example.test","state":"approved","role":"admin"`+pw+`}`, 200)
	call(t, a, owner, "member", `{"email":"student@example.test","state":"approved"`+pw+`}`, 200)
	second := login(t, a, "second@example.test")
	student := login(t, a, user)
	// A user cannot manage members, grant roles or see the member list.
	call(t, a, student, "member", `{"email":"x@example.test","state":"approved","role":"admin"}`, 403)
	call(t, a, student, "member", `{"email":"student@example.test","state":"approved","role":"admin"}`, 403)
	if strings.Contains(call(t, a, student, "dashboard", "", 200).Body.String(), `"members"`) {
		t.Fatal("user can see members")
	}
	// A second admin can add another admin but cannot touch the owner.
	call(t, a, second, "member", `{"email":"third@example.test","state":"approved","role":"admin"`+pw+`}`, 200)
	call(t, a, second, "member", `{"email":"admin@example.test","state":"blocked"}`, 403)
	call(t, a, second, "member", `{"email":"third@example.test","state":"approved","role":"bogus"}`, 403)
	call(t, a, second, "member", `{"email":"third@example.test","state":"blocked","role":"admin"}`, 403)
	// Users only list their own jobs; admins list all.
	if msg := a.enqueue(user, "Mine", report, 0, "x", "m1"); msg != "" {
		t.Fatal(msg)
	}
	if msg := a.enqueue("second@example.test", "Theirs", report, 0, "y", "m2"); msg != "" {
		t.Fatal(msg)
	}
	var d struct{ Jobs []map[string]any }
	check(json.Unmarshal(call(t, a, student, "dashboard", "", 200).Body.Bytes(), &d))
	if len(d.Jobs) != 1 {
		t.Fatalf("user sees %d jobs", len(d.Jobs))
	}
	check(json.Unmarshal(call(t, a, second, "dashboard", "", 200).Body.Bytes(), &d))
	if len(d.Jobs) != 2 {
		t.Fatalf("admin sees %d jobs", len(d.Jobs))
	}
	// Demoting and blocking remove admin rights.
	call(t, a, second, "member", `{"email":"third@example.test","state":"approved","role":"user"}`, 200)
	call(t, a, owner, "member", `{"email":"second@example.test","state":"blocked"}`, 200)
	call(t, a, second, "member", `{"email":"x@example.test","state":"approved"}`, 403)
	call(t, a, owner, "member", `{"email":"second@example.test","state":"approved"}`, 200)
	call(t, a, second, "member", `{"email":"x@example.test","state":"approved"}`, 403)
}
func TestPasswordReset(t *testing.T) {
	a := fixture(t)
	owner := login(t, a, a.admin)
	call(t, a, owner, "member", `{"email":"student@example.test","state":"approved","password":"first password"}`, 200)
	old := call(t, a, nil, "login", `{"email":"student@example.test","password":"first password"}`, 200).Result().Cookies()[0]
	call(t, a, old, "dashboard", "", 200)
	call(t, a, owner, "member", `{"email":"student@example.test","state":"approved","password":"second password"}`, 200)
	call(t, a, old, "pause", "{}", 401)
	call(t, a, nil, "login", `{"email":"student@example.test","password":"first password"}`, 401)
	call(t, a, nil, "login", `{"email":"student@example.test","password":"second password"}`, 200)
	if strings.Contains(a.one("SELECT password FROM users WHERE email=?", user)["password"].(string), "second password") {
		t.Fatal("password stored in plain text")
	}
}
func TestRemoveMember(t *testing.T) {
	a := fixture(t)
	owner := login(t, a, a.admin)
	call(t, a, owner, "member", `{"email":"student@example.test","state":"approved","password":"`+testPass+`"}`, 200)
	student := login(t, a, user)
	if msg := a.enqueue(user, "Mine", report, 0, "x", "m1"); msg != "" {
		t.Fatal(msg)
	}
	call(t, a, student, "remove", `{"email":"student@example.test"}`, 403)
	call(t, a, owner, "remove", `{"email":"admin@example.test"}`, 403)
	a.exec("UPDATE jobs SET state='running'")
	call(t, a, owner, "remove", `{"email":"student@example.test"}`, 409)
	a.exec("UPDATE jobs SET state='succeeded'")
	call(t, a, owner, "remove", `{"email":"student@example.test"}`, 200)
	call(t, a, student, "dashboard", "", 200)
	if a.one("SELECT 1 FROM users WHERE email=?", user) != nil || a.one("SELECT 1 FROM jobs WHERE email=?", user) != nil {
		t.Fatal("member data left behind")
	}
	call(t, a, nil, "login", `{"email":"student@example.test","password":"`+testPass+`"}`, 401)
}
func TestSessions(t *testing.T) {
	a := fixture(t)
	owner := login(t, a, a.admin)
	call(t, a, owner, "member", `{"email":"student@example.test","state":"approved","password":"`+testPass+`"}`, 200)
	call(t, a, owner, "member", `{"email":"other@example.test","state":"approved","password":"`+testPass+`"}`, 200)
	s, other := login(t, a, user), login(t, a, "other@example.test")
	var made struct{ ID int64 }
	check(json.Unmarshal(call(t, a, s, "ws_new", `{"title":"First"}`, 200).Body.Bytes(), &made))
	id := fmt.Sprint(made.ID)
	body := func(extra string) string { return `{"id":` + id + extra + `}` }
	// Strangers cannot read or change a session.
	call(t, a, other, "workspace?id="+id, "", 404)
	call(t, a, other, "ws_save", body(`,"code":"x"`), 400)
	call(t, a, other, "ws_run", body(""), 404)
	call(t, a, other, "ws_delete", body(""), 404)
	// The portal parses every reply as JSON, so mutations must not answer with an empty body.
	for _, step := range [][2]string{
		{"ws_save", body(`,"title":"Renamed","code":"-v 2 -print_symbols"`)},
		{"ws_upload", body(`,"name":"probe.csv","data":"` + base64.StdEncoding.EncodeToString([]byte("x")) + `"`)},
		{"ws_rmfile", body(`,"name":"probe.csv"`)},
	} {
		if got := call(t, a, s, step[0], step[1], 200).Body.String(); got != "true\n" {
			t.Fatalf("%s replied %q", step[0], got)
		}
	}
	call(t, a, s, "ws_save", body(`,"code":"bad\u0000"`), 400)
	// Files: flat names only, replaced case-insensitively, capped at 50.
	data := base64.StdEncoding.EncodeToString([]byte("a,b\n1,2\n"))
	call(t, a, s, "ws_upload", body(`,"name":"../x.csv","data":"`+data+`"`), 400)
	call(t, a, s, "ws_upload", body(`,"name":"Data.csv","data":"`+data+`"`), 200)
	call(t, a, s, "ws_upload", body(`,"name":"data.CSV","data":"`+data+`"`), 200)
	if n := len(a.list("SELECT name FROM workspace_files")); n != 1 {
		t.Fatalf("%d files", n)
	}
	for i := 0; i < maxInputFiles-1; i++ {
		call(t, a, s, "ws_upload", body(fmt.Sprintf(`,"name":"f%d.csv","data":"%s"`, i, data)), 200)
	}
	call(t, a, s, "ws_upload", body(`,"name":"extra.csv","data":"`+data+`"`), 409)
	call(t, a, other, "wsfile?id="+id+"&name=data.CSV", "", 404)
	if call(t, a, s, "wsfile?id="+id+"&name=data.CSV", "", 200).Body.String() != "a,b\n1,2\n" {
		t.Fatal("file content changed")
	}
	call(t, a, s, "ws_rmfile", body(`,"name":"extra.csv"`), 200)
	// Runs
	call(t, a, s, "ws_run", body(`,"code":"# nothing"`), 400)
	var run struct{ Run int64 }
	check(json.Unmarshal(call(t, a, s, "ws_run", body(`,"code":"-v 2 -print_symbols"`), 200).Body.Bytes(), &run))
	call(t, a, s, "ws_run", body(""), 409)
	row := a.one("SELECT ws,delivery,command FROM jobs WHERE id=?", run.Run)
	if row["delivery"] != "skipped" || row["ws"] != made.ID || len(a.jobInputs(run.Run)) != maxInputFiles {
		t.Fatalf("unexpected run %v", row)
	}
	// Runs do not show up in Jobs and do not use the e-mail quota.
	if strings.Contains(call(t, a, s, "dashboard", "", 200).Body.String(), `"title":"Renamed"`) {
		t.Fatal("session run listed as a job")
	}
	// Live output is served from a byte offset and never splits a character.
	a.exec("UPDATE jobs SET state='running',output=? WHERE id=?", "héllo\nwörld", run.Run)
	var got struct {
		Chunk       string
		Next, Total int
		State       string
	}
	live := fmt.Sprintf("run?id=%d&from=", run.Run)
	check(json.Unmarshal(call(t, a, s, live+"0", "", 200).Body.Bytes(), &got))
	if got.Chunk != "héllo\nwörld" || got.Next != got.Total || got.State != "running" {
		t.Fatalf("live %+v", got)
	}
	a.exec("UPDATE jobs SET output=? WHERE id=?", "ab\xc3", run.Run)
	check(json.Unmarshal(call(t, a, s, live+"0", "", 200).Body.Bytes(), &got))
	if got.Chunk != "ab" || got.Next != 2 {
		t.Fatalf("split character %+v", got)
	}
	check(json.Unmarshal(call(t, a, s, live+"99", "", 200).Body.Bytes(), &got))
	if got.Chunk != "ab" {
		t.Fatal("offset past the end must restart")
	}
	call(t, a, other, live+"0", "", 404)
	call(t, a, s, "action", fmt.Sprintf(`{"id":%d,"action":"cancel"}`, run.Run), 200)
	// Deleting a session removes its runs and files.
	if got := call(t, a, s, "ws_delete", body(""), 200).Body.String(); got != "true\n" {
		t.Fatalf("ws_delete replied %q", got)
	}
	if a.one("SELECT 1 FROM jobs WHERE ws=?", made.ID) != nil || a.one("SELECT 1 FROM workspace_files") != nil {
		t.Fatal("session data left behind")
	}
	// Pause blocks runs; the session limit applies.
	check(json.Unmarshal(call(t, a, s, "ws_new", `{}`, 200).Body.Bytes(), &made))
	call(t, a, owner, "pause", "{}", 200)
	call(t, a, s, "ws_run", fmt.Sprintf(`{"id":%d}`, made.ID), 409)
	for i := 1; i < maxWorkspaces; i++ {
		call(t, a, s, "ws_new", `{}`, 200)
	}
	call(t, a, s, "ws_new", `{}`, 409)
	// Removing a member removes their sessions too.
	call(t, a, owner, "remove", `{"email":"student@example.test"}`, 200)
	if a.one("SELECT 1 FROM workspaces WHERE email=?", user) != nil {
		t.Fatal("sessions left behind")
	}
}
func TestSessionFilePreview(t *testing.T) {
	a := fixture(t)
	owner := login(t, a, a.admin)
	var made struct{ ID int64 }
	check(json.Unmarshal(call(t, a, owner, "ws_new", `{}`, 200).Body.Bytes(), &made))
	id := fmt.Sprint(made.ID)
	// A 3 MB file must get through the request size limit.
	big := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("x"), 3<<20))
	call(t, a, owner, "ws_upload", `{"id":`+id+`,"name":"big.txt","data":"`+big+`"}`, 200)
	call(t, a, owner, "ws_rmfile", `{"id":`+id+`,"name":"big.txt"}`, 200)
	small := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4"))
	for _, name := range []string{"a.pdf", "page.html", "pic.svg"} {
		call(t, a, owner, "ws_upload", `{"id":`+id+`,"name":"`+name+`","data":"`+small+`"}`, 200)
	}
	get := func(name, query string) *httptest.ResponseRecorder {
		return call(t, a, owner, "wsfile?id="+id+"&name="+name+query, "", 200)
	}
	if h := get("a.pdf", "&inline=1").Header(); h.Get("Content-Type") != "application/pdf" || h.Get("Content-Disposition") != "inline" || h.Get("Content-Security-Policy") != "frame-ancestors 'self'" {
		t.Fatalf("pdf headers %v", h)
	}
	if h := get("a.pdf", "").Header(); !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download must stay an attachment: %v", h)
	}
	for _, name := range []string{"page.html", "pic.svg"} {
		h := get(name, "&inline=1").Header()
		if !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") || h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Security-Policy") == "frame-ancestors 'self'" {
			t.Fatalf("%s must never render inline: %v", name, h)
		}
	}
}

func TestReplyContinuesJob(t *testing.T) {
	a := fixture(t)
	a.exec("INSERT INTO users(email,state,created) VALUES('me@example.test','approved',?),('other@example.test','approved',?)", now(), now())
	mk := func(email, state string, ended int64, results []File, inputs []File) int64 {
		res := a.exec("INSERT INTO jobs(email,title,command,state,created,ended,files) VALUES(?,'Graph run',?,?,?,?,?)", email, field, state, now(), ended, encodeInputs(results))
		id, _ := res.LastInsertId()
		if inputs != nil {
			a.exec("INSERT INTO inputs(job,data) VALUES(?,?)", id, encodeInputs(inputs))
		}
		return id
	}
	parent := mk("me@example.test", "succeeded", now(), []File{{"result.csv", []byte("r")}, {"report.pdf", []byte("%PDF")}, {"data.csv", []byte("new")}}, []File{{"data.csv", []byte("old")}, {"keep.txt", []byte("k")}})
	foreign := mk("other@example.test", "succeeded", now(), nil, nil)
	running := mk("me@example.test", "running", 0, nil, nil)
	expired := mk("me@example.test", "succeeded", now()-retentionSeconds-5, nil, nil)
	reply := func(n int64, text string, headers map[string]string) Mail {
		return Mail{ID: fmt.Sprint("id", n, len(text)), From: "me@example.test", To: []string{a.inbox}, Subject: fmt.Sprintf("Re: [Orbiter #%d] succeeded", n), Text: text, Headers: headers}
	}
	block := "BEGIN ORBITER\n-v 2 -print_symbols\nEND ORBITER\n"
	quoted := "> Orbiter job #1\n> To continue, reply with a block between BEGIN ORBITER and END ORBITER lines.\n> BEGIN ORBITER\n> -v 9 old\n> END ORBITER\n"
	if err := a.ingest(reply(parent, block+"\nOn Monday, Orbiter wrote:\n"+quoted, map[string]string{"In-Reply-To": "<x@y>"})); err != nil {
		t.Fatal(err)
	}
	j := a.one("SELECT * FROM jobs WHERE cont=?", parent)
	if j == nil || j["state"] != "queued" || j["command"] != "-v 2 -print_symbols" || !strings.HasPrefix(j["title"].(string), fmt.Sprintf("Continues #%d", parent)) {
		t.Fatalf("%v", j)
	}
	got := map[string]string{}
	for _, f := range a.jobInputs(j["id"].(int64)) {
		got[f.Name] = string(f.Data)
	}
	// Results win over inputs, PDFs are not carried, untouched inputs stay.
	if len(got) != 3 || got["data.csv"] != "new" || got["result.csv"] != "r" || got["keep.txt"] != "k" {
		t.Fatalf("carried %v", got)
	}
	if !strings.Contains(j["note"].(string), "Continuing from job") {
		t.Fatal(j["note"])
	}
	// Someone else's, unfinished and expired jobs get one generic notice and no queued job.
	for _, id := range []int64{foreign, running, expired, 99999} {
		before := a.one("SELECT count(*) AS n FROM jobs WHERE state='queued'")["n"]
		a.exec("UPDATE jobs SET state='succeeded' WHERE state='queued'") // keep the per-user waiting limit out of the way
		if err := a.ingest(reply(id, block, nil)); err != nil {
			t.Fatal(err)
		}
		if n := a.one("SELECT count(*) AS n FROM jobs WHERE state='queued'")["n"]; n != int64(0) {
			t.Fatalf("job %d was queued (%v before)", id, before)
		}
		note := a.one("SELECT note FROM jobs WHERE email='me@example.test' ORDER BY id DESC LIMIT 1")["note"].(string)
		if !strings.Contains(note, "is not available") {
			t.Fatalf("job %d: %q", id, note)
		}
	}
	// A reply to something that is not ours, and a message with several blocks, are ignored.
	n := a.one("SELECT count(*) AS n FROM jobs")["n"]
	m := Mail{ID: "plain", From: "me@example.test", To: []string{a.inbox}, Subject: "Re: lunch", Text: block, Headers: map[string]string{"In-Reply-To": "<x@y>"}}
	check(a.ingest(m))
	check(a.ingest(reply(parent, block+block, nil)))
	if a.one("SELECT count(*) AS n FROM jobs")["n"] != n {
		t.Fatal("ignored messages created jobs")
	}
}

func TestClientIP(t *testing.T) {
	req := func(peer, header string) *http.Request {
		r := httptest.NewRequest("POST", "/api/login", nil)
		r.RemoteAddr = peer + ":5555"
		if header != "" {
			r.Header.Set("X-Forwarded-For", header)
		}
		return r
	}
	a := &App{}
	if got := a.clientIP(req("127.0.0.1", "9.9.9.9")); got != "127.0.0.1" {
		t.Fatal("header must be ignored unless configured:", got)
	}
	a.ipHeader = "X-Forwarded-For"
	for _, c := range []struct{ peer, header, want string }{
		{"127.0.0.1", "203.0.113.7", "203.0.113.7"},
		{"127.0.0.1", "6.6.6.6, 203.0.113.7", "203.0.113.7"}, // the client cannot choose the last entry
		{"10.1.2.3", "203.0.113.7", "203.0.113.7"},
		{"198.51.100.4", "6.6.6.6", "198.51.100.4"}, // direct public peer: spoofing ignored
		{"127.0.0.1", "not-an-ip", "127.0.0.1"},
		{"127.0.0.1", "", "127.0.0.1"},
	} {
		if got := a.clientIP(req(c.peer, c.header)); got != c.want {
			t.Errorf("%+v got %s", c, got)
		}
	}
}

func TestDailyQuotaPostponesDelivery(t *testing.T) {
	a := fixture(t)
	a.local = false
	for i := 0; i < 2; i++ {
		if msg := a.enqueue(a.admin, fmt.Sprint("Tables ", i), tables, 0, "", ""); msg != "" {
			t.Fatal(msg)
		}
	}
	a.exec("UPDATE jobs SET ended=?,state='succeeded',delivery='pending'", now())
	calls := 0
	status := 429
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if status == 429 {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"name":"daily_quota_exceeded","message":"quota"}`)
			return
		}
		fmt.Fprint(w, `{"id":"delivered"}`)
	}))
	defer server.Close()
	a.api, a.key = server.URL, "test"
	if !a.deliverOne() {
		t.Fatal("a due message should have been attempted")
	}
	row := a.one("SELECT attempts,retry,delivery FROM jobs WHERE id=1")
	// Kept, no retry used up, and held until after midnight UTC.
	if row["delivery"] != "pending" || row["attempts"] != int64(0) || row["retry"].(int64) <= now()+60 {
		t.Fatalf("%v", row)
	}
	// While the limit lasts, other messages are not even tried.
	if a.deliverOne() || calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	// After the limit has passed, delivery resumes.
	status = 200
	a.sendBlock.Store(0)
	a.exec("UPDATE jobs SET retry=0")
	for a.deliverOne() {
	}
	if n := a.one("SELECT count(*) AS n FROM jobs WHERE delivery='sent'")["n"]; n != int64(2) {
		t.Fatalf("sent=%v", n)
	}
}

// The result goes out as a reply inside the sender's conversation, and the
// sender's next reply in that conversation continues from it.
func TestResultsStayInTheConversation(t *testing.T) {
	a := fixture(t)
	a.local = false
	a.exec("INSERT INTO users(email,state,created) VALUES('me@example.test','approved',?)", now())
	sent := make(chan map[string]any, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		check(json.NewDecoder(r.Body).Decode(&body))
		sent <- body
		fmt.Fprint(w, `{"id":"out"}`)
	}))
	defer server.Close()
	a.api, a.key = server.URL, "test"

	first := Mail{ID: "e1", MID: "<m1@mail.example>", From: "Me <me@example.test>", To: []string{a.inbox}, Subject: "My Hamming test",
		Text: "hi\nBEGIN ORBITER\n" + tables + "\nEND ORBITER\n"}
	check(a.ingest(first))
	job := a.one("SELECT id,mid,subj,refs FROM jobs ORDER BY id DESC LIMIT 1")
	if job["mid"] != "<m1@mail.example>" || job["subj"] != "My Hamming test" || job["refs"] != "<m1@mail.example>" {
		t.Fatalf("%v", job)
	}
	a.exec("UPDATE jobs SET state='succeeded',ended=?,delivery='pending',files=?", now(), encodeInputs([]File{{"out.csv", []byte("1")}}))
	a.deliverOne()
	body := <-sent
	hdr := body["headers"].(map[string]any)
	if body["subject"] != "Re: My Hamming test" || hdr["In-Reply-To"] != "<m1@mail.example>" || hdr["References"] != "<m1@mail.example>" || hdr["Auto-Submitted"] != "auto-generated" {
		t.Fatalf("%v", body)
	}

	// The user answers our mail: their client quotes the thread in References.
	reply := Mail{ID: "e2", MID: "<m2@mail.example>", From: "me@example.test", To: []string{a.inbox}, Subject: "Re: My Hamming test",
		Text:    "BEGIN ORBITER\n-v 2 -print_symbols\nEND ORBITER\n\n> old text",
		Headers: map[string]string{"In-Reply-To": "<ourid@resend.example>", "References": "<m1@mail.example> <ourid@resend.example>"}}
	check(a.ingest(reply))
	next := a.one("SELECT id,cont,refs,state FROM jobs ORDER BY id DESC LIMIT 1")
	if next["cont"] != job["id"] || next["state"] != "queued" || next["refs"] != "<m1@mail.example> <ourid@resend.example> <m2@mail.example>" {
		t.Fatalf("%v", next)
	}
	files := a.jobInputs(next["id"].(int64))
	if len(files) != 1 || files[0].Name != "out.csv" {
		t.Fatalf("results of the first job were not carried: %v", files)
	}
	// While that job runs, another reply is told to wait and creates no job.
	again := reply
	again.ID, again.MID = "e3", "<m3@mail.example>"
	again.Headers = map[string]string{"In-Reply-To": "<m2@mail.example>", "References": "<m1@mail.example> <ourid@resend.example> <m2@mail.example>"}
	check(a.ingest(again))
	if a.one("SELECT count(*) AS n FROM jobs WHERE state='queued'")["n"] != int64(1) {
		t.Fatal("a second job was queued while the first continuation is waiting")
	}
	note := a.one("SELECT note FROM jobs ORDER BY id DESC LIMIT 1")["note"]
	if !strings.Contains(fmt.Sprint(note), "has not finished yet") {
		t.Fatal(note)
	}
	// Someone else's thread ids lead nowhere.
	stranger := Mail{ID: "e4", MID: "<x@x>", From: "me@example.test", To: []string{a.inbox}, Subject: "Re: unrelated", Text: "BEGIN ORBITER\n-v 2\nEND ORBITER\n",
		Headers: map[string]string{"In-Reply-To": "<nobody@else>"}}
	before := a.one("SELECT count(*) AS n FROM jobs")["n"]
	check(a.ingest(stranger))
	if a.one("SELECT count(*) AS n FROM jobs")["n"] != before {
		t.Fatal("a reply to an unknown conversation created a job")
	}
}

// School and corporate mail systems often send HTML, or text with client noise.
func TestHTMLAndNoisyMail(t *testing.T) {
	const block = "orbiter -v 2 -define S -set -here \"2,3\" -end\n-print_symbols"
	htmlBody := "<html><head><style>p{}</style></head><body>Hello<div><pre><font face=\"x\">BEGIN ORBITER\n" +
		"orbiter -v 2 -define S -set -here &quot;2,3&quot; -end<br>\n-print_symbols\nEND ORBITER</font></pre></div>" +
		"<div>Disclaimer:&nbsp;<a href=\"https://x.example\">here</a></div></body></html>"
	cases := map[string]Mail{
		"html only":     {HTML: htmlBody},
		"empty text":    {Text: " \n", HTML: htmlBody},
		"nbsp and tabs": {Text: "BEGIN ORBITER \t\n" + strings.ReplaceAll(block, " -end", " -end") + "  \nEND ORBITER \n"},
		"smart quotes":  {Text: "BEGIN ORBITER\norbiter -v 2 -define S -set -here “2,3” -end\n-print_symbols\nEND ORBITER\n"},
		"crlf":          {Text: strings.ReplaceAll("BEGIN ORBITER\n"+block+"\nEND ORBITER\n", "\n", "\r\n")},
	}
	for name, m := range cases {
		a := fixture(t)
		a.exec("INSERT INTO users(email,state,created) VALUES('me@example.test','approved',?)", now())
		m.ID, m.From, m.To, m.Subject = "id-"+strings.ReplaceAll(name, " ", "-"), "Me <me@example.test>", []string{a.inbox}, "Test"
		check(a.ingest(m))
		j := a.one("SELECT command FROM jobs ORDER BY id DESC LIMIT 1")
		if j == nil || strings.TrimSpace(j["command"].(string)) != block {
			t.Errorf("%s: got %v", name, j)
			continue
		}
		if _, err := parsePipeline(j["command"].(string)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The legal footer below the block must never leak into the command.
	if bodyText(Mail{HTML: htmlBody}) == "" || strings.Contains(cleanBody(bodyText(Mail{HTML: htmlBody})), "<") {
		t.Error("tags left in converted text")
	}
}

func TestFaviconIsServed(t *testing.T) {
	a := fixture(t)
	for path, kind := range map[string]string{"/favicon.svg": "image/svg+xml", "/favicon.ico": "image/", "/favicon-32.png": "image/png", "/apple-touch-icon.png": "image/png"} {
		w := httptest.NewRecorder()
		a.routes().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), kind) || w.Body.Len() == 0 {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

func TestEveryoneOnTheMailGetsTheAnswer(t *testing.T) {
	a := fixture(t)
	a.local = false
	a.exec("INSERT INTO users(email,state,created) VALUES('me@example.test','approved',?)", now())
	sent := make(chan map[string]any, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		check(json.NewDecoder(r.Body).Decode(&body))
		sent <- body
		fmt.Fprint(w, `{"id":"out"}`)
	}))
	defer server.Close()
	a.api, a.key = server.URL, "test"
	// The inbox in CC, a second address in To, a duplicate and the sender again.
	m := Mail{ID: "e1", MID: "<m1@mail.example>", From: "Me <me@example.test>", To: []string{"Boss <boss@example.test>", "me@example.test"},
		CC: []string{a.inbox, "Colleague <colleague@example.test>", "boss@example.test"}, Subject: "Shared",
		Text: "BEGIN ORBITER\n" + tables + "\nEND ORBITER\n"}
	check(a.ingest(m))
	a.exec("UPDATE jobs SET state='succeeded',ended=?,delivery='pending'", now())
	a.deliverOne()
	body := <-sent
	if fmt.Sprint(body["to"]) != "[me@example.test]" || fmt.Sprint(body["cc"]) != "[boss@example.test colleague@example.test]" {
		t.Fatalf("%v", body)
	}
	// A message that does not include the inbox at all is still ignored.
	n := a.one("SELECT count(*) AS n FROM jobs")["n"]
	m.ID, m.MID, m.To, m.CC = "e2", "<m2@mail.example>", []string{"boss@example.test"}, nil
	check(a.ingest(m))
	if a.one("SELECT count(*) AS n FROM jobs")["n"] != n {
		t.Fatal("mail without the inbox created a job")
	}
}

func TestLargeResultsStayInThePortal(t *testing.T) {
	a := fixture(t)
	a.local = false
	a.exec("INSERT INTO users(email,state,created) VALUES('me@example.test','approved',?)", now())
	sent := make(chan map[string]any, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		check(json.NewDecoder(r.Body).Decode(&body))
		sent <- body
		fmt.Fprint(w, `{"id":"out"}`)
	}))
	defer server.Close()
	a.api, a.key = server.URL, "test"
	check(a.ingest(Mail{ID: "e1", MID: "<m1@mail.example>", From: "me@example.test", To: []string{a.inbox}, Subject: "Big",
		Text: "BEGIN ORBITER\n" + tables + "\nEND ORBITER\n"}))
	a.exec("UPDATE jobs SET state='succeeded',ended=?,delivery='pending',files=?", now(),
		encodeInputs([]File{{"small.csv", []byte("1")}, {"big.csv", make([]byte, mailBytes)}}))
	a.deliverOne()
	body := <-sent
	text := fmt.Sprint(body["text"])
	attachments, _ := json.Marshal(body["attachments"])
	if !strings.Contains(string(attachments), "small.csv") || strings.Contains(string(attachments), "big.csv") || !strings.Contains(text, "big.csv") {
		t.Fatalf("%s\n%s", attachments, text)
	}
}
