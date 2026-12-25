package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	_ "github.com/mattn/go-sqlite3"
	"log"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

type App struct {
	db                                                      *sql.DB
	origin, inbox, admin, adminPass, from, key, secret, api string
	local                                                   bool
	sendBlock                                               atomic.Int64 // unix time before which no e-mail is sent (provider limit)
	ipHeader                                                string       // header with the real client IP, set by a trusted reverse proxy
	dir                                                     string       // data directory; empty in tests
	workWake, deliverWake                                   *waker
	magmaWake, magmaAnswer                                  *waker // see magma.go
}

func env(name, def string) string {
	if s := os.Getenv(name); s != "" {
		return s
	}
	return def
}
func token(n int) string   { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func address(s string) string {
	m, err := mail.ParseAddress(strings.TrimSpace(s))
	if err != nil || len(m.Address) > 254 || strings.ContainsAny(m.Address, " \r\n<>") {
		return ""
	}
	return strings.ToLower(m.Address)
}
func now() int64 { return time.Now().Unix() }
func check(err error) {
	if err != nil {
		panic(err)
	}
}
func (a *App) exec(q string, args ...any) sql.Result {
	r, e := a.db.Exec(q, args...)
	check(e)
	return r
}
func (a *App) list(q string, args ...any) []map[string]any {
	rows, e := a.db.Query(q, args...)
	check(e)
	defer rows.Close()
	names, e := rows.Columns()
	check(e)
	all := []map[string]any{}
	for rows.Next() {
		m := map[string]any{}
		cols := make([]any, len(names))
		for i := range cols {
			cols[i] = new(any)
		}
		check(rows.Scan(cols...))
		for i, k := range names {
			m[k] = *cols[i].(*any)
		}
		all = append(all, m)
	}
	check(rows.Err())
	return all
}
func (a *App) one(q string, args ...any) map[string]any {
	s := a.list(q, args...)
	if len(s) > 0 {
		return s[0]
	}
	return nil
}
func (a *App) open(path string) {
	db, err := sql.Open("sqlite3", path+"?_busy_timeout=10000&_journal_mode=WAL&_foreign_keys=on&_secure_delete=on&_txlock=immediate")
	check(err)
	db.SetMaxOpenConns(1)
	a.db = db
	a.exec(`
 CREATE TABLE IF NOT EXISTS users(email TEXT PRIMARY KEY, state TEXT NOT NULL, created INTEGER, role TEXT NOT NULL DEFAULT 'user');
 CREATE TABLE IF NOT EXISTS sessions(hash TEXT PRIMARY KEY,email TEXT REFERENCES users, expires INTEGER);
 CREATE TABLE IF NOT EXISTS limits(k TEXT PRIMARY KEY, n INTEGER, expires INTEGER);
 CREATE TABLE IF NOT EXISTS receipts(id TEXT PRIMARY KEY, mid TEXT UNIQUE, created INTEGER);
 CREATE TABLE IF NOT EXISTS jobs(
 id INTEGER PRIMARY KEY AUTOINCREMENT,email TEXT REFERENCES users, title TEXT, command TEXT,
 state TEXT, created INTEGER, started INTEGER, ended INTEGER, parent INTEGER, note TEXT DEFAULT '',
 output TEXT DEFAULT '', files BLOB, delivery TEXT DEFAULT 'waiting', attempts INTEGER DEFAULT 0, retry INTEGER DEFAULT 0
 );
 CREATE INDEX IF NOT EXISTS jobs_owner ON jobs(email,created);
 CREATE INDEX IF NOT EXISTS jobs_queue ON jobs(state,id);
 CREATE TABLE IF NOT EXISTS inputs(job INTEGER PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE, data BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS timeouts(job INTEGER PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE, fingerprint TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS terminal(job INTEGER REFERENCES jobs(id) ON DELETE CASCADE, part INTEGER, data BLOB NOT NULL, PRIMARY KEY(job,part));
 CREATE TABLE IF NOT EXISTS settings(id INTEGER PRIMARY KEY,paused INTEGER);
 CREATE TABLE IF NOT EXISTS workspaces(id INTEGER PRIMARY KEY AUTOINCREMENT,email TEXT NOT NULL REFERENCES users,title TEXT NOT NULL,code TEXT NOT NULL,created INTEGER,updated INTEGER);
 CREATE INDEX IF NOT EXISTS workspaces_owner ON workspaces(email,updated);
 CREATE TABLE IF NOT EXISTS workspace_files(ws INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,name TEXT NOT NULL,data BLOB NOT NULL,PRIMARY KEY(ws,name));
 INSERT OR IGNORE INTO settings(id,paused) VALUES (1,0);`)
	a.exec(magmaSchema)
	// Both processes may start together. _txlock=immediate serializes the
	// schema check and migration on databases from the original pilot.
	tx, err := db.Begin()
	check(err)
	defer tx.Rollback()
	var hasPersonalKey bool
	check(tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('users') WHERE name='secret')").Scan(&hasPersonalKey))
	if hasPersonalKey {
		_, err = tx.Exec("ALTER TABLE users DROP COLUMN secret")
		check(err)
	}
	var hasRole bool
	check(tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('users') WHERE name='role')").Scan(&hasRole))
	if !hasRole {
		_, err = tx.Exec("ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'user'")
		check(err)
	}
	for _, m := range [][2]string{{"jobs", "ws INTEGER"}, {"jobs", "cont INTEGER"}, {"jobs", "mid TEXT"}, {"jobs", "subj TEXT"}, {"jobs", "refs TEXT"}, {"jobs", "cc TEXT"}, {"settings", "worker_seen INTEGER NOT NULL DEFAULT 0"}, {"settings", "worker_limits TEXT NOT NULL DEFAULT ''"}} {
		var has bool
		col := strings.Fields(m[1])[0]
		check(tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('"+m[0]+"') WHERE name=?)", col).Scan(&has))
		if !has {
			_, err = tx.Exec("ALTER TABLE " + m[0] + " ADD COLUMN " + m[1])
			check(err)
		}
	}
	_, err = tx.Exec("CREATE INDEX IF NOT EXISTS jobs_mid ON jobs(email,mid)")
	check(err)
	var hasPassword bool
	check(tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('users') WHERE name='password')").Scan(&hasPassword))
	if !hasPassword {
		_, err = tx.Exec("ALTER TABLE users ADD COLUMN password TEXT NOT NULL DEFAULT ''")
		check(err)
	}
	check(tx.Commit())
	if a.admin != "" {
		a.exec("INSERT INTO users(email,state,created,role) VALUES(?, 'approved',?,'admin') ON CONFLICT(email) DO UPDATE SET state='approved',role='admin'", a.admin, now())
		if row := a.one("SELECT password FROM users WHERE email=?", a.admin); a.adminPass != "" && !checkPassword(row["password"].(string), a.adminPass) {
			a.exec("UPDATE users SET password=? WHERE email=?", hashPassword(a.adminPass), a.admin)
		}
	}
}

// Default owner password for the loopback-only local mode.
const localPassword = "orbiter-local"

func main() {
	addr := env("LISTEN", "127.0.0.1:8090")
	a := &App{origin: env("ORIGIN", "http://"+addr), admin: address(env("ADMIN_EMAIL", "admin@example.test")), adminPass: os.Getenv("ADMIN_PASSWORD"), inbox: address(env("INBOX", "orbiter@orbiter.example.org")), from: os.Getenv("RESEND_FROM"), key: os.Getenv("RESEND_API_KEY"), secret: os.Getenv("RESEND_WEBHOOK_SECRET"), api: "https://api.resend.com", local: os.Getenv("LOCAL_MAIL") == "1", ipHeader: os.Getenv("CLIENT_IP_HEADER")}
	worker := len(os.Args) > 1 && os.Args[1] == "worker"
	samples := len(os.Args) > 1 && os.Args[1] == "samples"
	if samples && !a.local {
		log.Fatal("Sample mail is only available in local mode")
	}
	if a.admin == "" || a.inbox == "" {
		log.Fatal("Invalid ADMIN_EMAIL or INBOX")
	}
	if a.local && a.adminPass == "" {
		a.adminPass = localPassword
	}
	if a.local {
		if !strings.HasPrefix(addr, "127.0.0.1:") || a.origin != "http://"+addr || a.key != "" {
			log.Fatal("Local mail requires loopback HTTP with no Resend API key")
		}
	} else if !worker && (a.key == "" || a.secret == "" || address(a.from) == "" || !strings.HasPrefix(a.origin, "https://") || os.Getenv("ADMIN_EMAIL") == "" || len(a.adminPass) < minPassword || os.Getenv("INBOX") == "") {
		log.Fatal("Configure Resend, ADMIN_EMAIL, ADMIN_PASSWORD (8+ characters), INBOX and HTTPS ORIGIN or run make dev")
	}
	dir := env("DATA_DIR", "var")
	if a.local {
		dir = filepath.Join(dir, "preview")
	}
	check(os.MkdirAll(dir, 0700))
	a.dir = dir
	if worker {
		a.admin = ""
		var err error
		limits, err = loadLimits()
		if err != nil {
			log.Fatal(err)
		}
		lock, err := os.OpenFile(filepath.Join(dir, "worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
		check(err)
		defer lock.Close()
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			log.Fatal("Worker already running")
		}
	}
	a.open(filepath.Join(dir, "orbiter.db"))
	defer a.db.Close()
	if samples {
		a.samples()
		return
	}
	if worker {
		a.work()
		return
	}
	a.deliverWake = newWaker()
	if err := listen(dir, "deliver", a.deliverWake.notify); err != nil {
		log.Printf("Delivery pipe unavailable, falling back to polling: %v", err)
	}
	a.startMagmaWeb()
	go a.deliver()
	log.Println("Orbiter portal", a.origin)
	s := http.Server{Addr: addr, Handler: a.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(s.ListenAndServe())
}
func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	check(json.NewEncoder(w).Encode(v))
}
func fail(w http.ResponseWriter, n int, msg string) { http.Error(w, msg, n) }
func (a *App) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /webhooks/resend", a.receive)
	m.HandleFunc("/api/", a.apiHandler)
	a.magmaRoutes(m)
	for _, f := range []string{"app.js", "style.css", "index.html", "favicon.svg", "favicon.ico", "favicon-32.png", "apple-touch-icon.png"} {
		m.HandleFunc("GET /"+f, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "public/"+f) })
	}
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "public/index.html") })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.local && strings.HasPrefix(a.origin, "http://") && "http://"+r.Host != a.origin {
			fail(w, 403, "Invalid local host")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		limit := int64(256 << 10)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			limit = 8 << 20 // session uploads carry up to 4 MiB of base64 data
		} else if strings.HasPrefix(r.URL.Path, "/magma/") {
			limit = magmaAnswerBytes
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		m.ServeHTTP(w, r)
	})
}
