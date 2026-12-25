package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Input struct {
	Email, Password, Action, State, Role string
	Name, Data                           string
	File, Target                         string // run one makefile target
	Title, Code                          *string
	ID                                   int64
}

func (a *App) limit(k string, n, seconds int) bool {
	row := a.one("INSERT INTO limits VALUES(?,1,?) ON CONFLICT(k) DO UPDATE SET n=IFNULL(n,0)+1 WHERE expires>? RETURNING n", k, now()+int64(seconds), now())
	if row == nil {
		a.exec("DELETE FROM limits WHERE k=? AND expires<=?", k, now())
		return a.limit(k, n, seconds)
	}
	return row["n"].(int64) <= int64(n)
}
func (a *App) apiHandler(w http.ResponseWriter, r *http.Request) {
	var in Input
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	if r.Method != "GET" {
		if r.Method != "POST" || r.Header.Get("Origin") != a.origin || r.Header.Get("Content-Type") != "application/json" {
			fail(w, 403, "Invalid request origin")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, 400, "Invalid request")
			return
		}
	} else if !strings.Contains(" dashboard job file terminal workspaces workspace wsfile run ", " "+path+" ") {
		fail(w, 405, "POST required")
		return
	}
	if path == "login" {
		a.auth(w, r, path, in)
		return
	}
	c, _ := r.Cookie("session")
	var u map[string]any
	if c != nil {
		u = a.one("SELECT users.email,state,role FROM users JOIN sessions USING(email) WHERE sessions.hash=? AND expires>?", hash(c.Value), now())
	}
	if path == "logout" {
		if c != nil {
			a.exec("DELETE FROM sessions WHERE hash=?", hash(c.Value))
		}
		http.SetCookie(w, &http.Cookie{Name: "session", Path: "/", MaxAge: -1})
		reply(w, true)
		return
	}
	if u == nil {
		if path == "dashboard" {
			reply(w, map[string]any{"local": a.local})
			return
		}
		fail(w, 401, "Sign in again")
		return
	}
	email := u["email"].(string)
	admin := u["state"] == "approved" && u["role"] == "admin"
	data := map[string]any{"email": email, "admin": admin, "role": u["role"], "owner": email == a.admin, "state": u["state"], "local": a.local}
	if u["state"] != "approved" {
		if path == "dashboard" {
			reply(w, data)
		} else {
			fail(w, 403, "Account is not approved")
		}
		return
	}
	switch path {
	case "dashboard":
		data["inbox"] = a.inbox
		data["paused"] = a.one("SELECT paused FROM settings")["paused"]
		data["engine"] = a.engineUp()
		data["limits"] = a.workerLimits()
		data["jobs"] = a.list("SELECT id,email,title,state,created,started,ended,delivery,parent FROM jobs WHERE (email=? OR ?) AND ws IS NULL ORDER BY id DESC", email, admin)
		if admin {
			data["members"] = a.list("SELECT email,state,role,created,password!='' AS login,(SELECT count(*) FROM jobs WHERE jobs.email=users.email) AS jobs FROM users ORDER BY state='pending' DESC,created DESC")
			for _, m := range data["members"].([]map[string]any) {
				m["owner"] = m["email"] == a.admin
			}
			data["magma"] = a.magmaClients()
		}
		reply(w, data)
		return
	case "member":
		target := address(in.Email)
		if !admin || target == "" || target == a.admin || !(in.State == "approved" || in.State == "blocked" || in.State == "rejected") || !(in.Role == "" || in.Role == "user" || in.Role == "admin") || (in.Role == "admin" && in.State != "approved") {
			fail(w, 403, "Invalid account change")
			return
		}
		if in.Password != "" && (len(in.Password) < minPassword || len(in.Password) > 128) {
			fail(w, 400, "Password must be 8 to 128 characters")
			return
		}
		if in.Password == "" && a.one("SELECT 1 FROM users WHERE email=?", target) == nil {
			fail(w, 400, "Set a password for the new member")
			return
		}
		var pass string
		if in.Password != "" {
			pass = hashPassword(in.Password)
		}
		tx, err := a.db.Begin()
		check(err)
		defer tx.Rollback()
		_, err = tx.Exec("INSERT INTO users(email,state,created) VALUES(?,?,?) ON CONFLICT(email) DO UPDATE SET state=excluded.state WHERE users.state!=excluded.state", target, in.State, now())
		check(err)
		if pass != "" {
			_, err = tx.Exec("UPDATE users SET password=? WHERE email=?", pass, target)
			check(err)
			if target != email {
				_, err = tx.Exec("DELETE FROM sessions WHERE email=?", target)
				check(err)
			}
		}
		if in.State != "approved" {
			_, err = tx.Exec("UPDATE users SET role='user' WHERE email=?", target)
			check(err)
			_, err = tx.Exec("UPDATE jobs SET state='cancelled', ended=?,delivery='skipped' WHERE email=? AND state IN ('queued','running')", now(), target)
			check(err)
			_, err = tx.Exec("UPDATE jobs SET delivery='skipped' WHERE email=? AND delivery='pending'", target)
			check(err)
		}
		if in.Role != "" {
			_, err = tx.Exec("UPDATE users SET role=? WHERE email=?", in.Role, target)
			check(err)
		}
		check(tx.Commit())
	case "remove":
		target := address(in.Email)
		if !admin || target == "" || target == a.admin || target == email {
			fail(w, 403, "Invalid account change")
			return
		}
		if a.one("SELECT 1 FROM jobs WHERE email=? AND state='running'", target) != nil {
			fail(w, 409, "This member has a running job. Block the account or wait for it to finish.")
			return
		}
		tx, err := a.db.Begin()
		check(err)
		defer tx.Rollback()
		for _, q := range []string{"DELETE FROM sessions WHERE email=?", "DELETE FROM jobs WHERE email=?", "DELETE FROM workspaces WHERE email=?", "DELETE FROM users WHERE email=?"} {
			_, err = tx.Exec(q, target)
			check(err)
		}
		check(tx.Commit())
	case "pause":
		if !admin {
			fail(w, 403, "Administrator only")
			return
		}
		a.exec("UPDATE settings SET paused=1-paused")
		a.wakeWorker() // resuming releases queued jobs
	case "magma_add", "magma_remove":
		if !admin {
			fail(w, 403, "Administrator only")
			return
		}
		a.magmaAdmin(w, path, in)
		return
	case "job", "file", "terminal":
		job := a.one("SELECT * FROM jobs WHERE id=? AND (email=? OR ?)", r.URL.Query().Get("id"), email, admin)
		if job == nil {
			fail(w, 404, "Job not found")
			return
		}
		if end, ok := job["ended"].(int64); ok {
			job["expires"] = end + retentionSeconds
			if end <= now()-retentionSeconds {
				if path != "job" {
					fail(w, 404, "Results expired")
					return
				}
				job["files"] = []string{}
				job["command"] = ""
				job["output"] = ""
				reply(w, job)
				return
			}
		}
		if path == "terminal" {
			a.terminalDownload(w, job["id"].(int64))
			return
		}
		files := decode(job["files"])
		delete(job, "files")
		names := []string{}
		for _, file := range files {
			if path == "file" && file.Name == r.URL.Query().Get("name") {
				serveFile(w, r, file.Name, file.Data)
				return
			}
			names = append(names, file.Name)
		}
		if path == "file" {
			fail(w, 404, "File unavailable")
			return
		}
		job["files"] = names
		job["hasTerminal"] = job["output"] != "" || a.one("SELECT part FROM terminal WHERE job=? LIMIT 1", job["id"]) != nil
		job["inputs"] = inputNames(a.jobInputs(job["id"].(int64)))
		reply(w, job)
		return
	case "action":
		j := a.one("SELECT * FROM jobs WHERE id=? AND (email=? OR ?)", in.ID, email, admin)
		if j == nil {
			fail(w, 404, "Job not found")
			return
		}
		switch in.Action {
		case "cancel":
			res := a.exec("UPDATE jobs SET state='cancelled',delivery='skipped',ended=? WHERE id=? AND state IN ('queued','running')", now(), in.ID)
			if n, _ := res.RowsAffected(); n == 0 {
				fail(w, 409, "Job already ended")
				return
			}
		case "rerun":
			if j["state"] == "queued" || j["state"] == "running" || j["command"] == "" {
				fail(w, 409, "Job cannot be restarted")
				return
			}
			if msg := a.enqueue(j["email"].(string), j["title"].(string), j["command"].(string), in.ID, "", ""); msg != "" {
				fail(w, 409, msg)
				return
			}
		default:
			fail(w, 400, "Unknown action")
			return
		}
	default:
		if !a.workspaceAPI(w, r, path, in, email) {
			fail(w, 404, "Unknown endpoint")
		}
		return
	}
	reply(w, true)
}

const minPassword = 8
const passIterations = 600000

func hashPassword(p string) string {
	salt := make([]byte, 16)
	_, err := rand.Read(salt)
	check(err)
	return passwordHash(p, salt, passIterations)
}
func passwordHash(p string, salt []byte, iter int) string {
	k, err := pbkdf2.Key(sha256.New, p, salt, iter, 32)
	check(err)
	return fmt.Sprintf("pbkdf2$%d$%x$%x", iter, salt, k)
}

// A real hash to compare against when the account is unknown, so the
// response time does not reveal which addresses exist.
var decoyPassword = sync.OnceValue(func() string { return hashPassword(token(16)) })

func checkPassword(stored, p string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	salt, err2 := hex.DecodeString(parts[2])
	if err != nil || err2 != nil || iter < 1 || iter > 5000000 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(passwordHash(p, salt, iter)), []byte(stored)) == 1
}
func (a *App) auth(w http.ResponseWriter, r *http.Request, path string, in Input) {
	email := address(in.Email)
	if email == "" || strings.ToLower(in.Email) != email || in.Password == "" || len(in.Password) > 128 {
		fail(w, 400, "Enter your email address and password")
		return
	}
	host := a.clientIP(r)
	if !a.limit("mail:"+email, 10, 600) || !a.limit("ip:"+host, 60, 600) {
		fail(w, 429, "Too many requests. Try again in 10 minutes.")
		return
	}
	stored := decoyPassword()
	known := false
	if row := a.one("SELECT password FROM users WHERE email=?", email); row != nil && row["password"] != "" {
		stored, known = row["password"].(string), true
	}
	if !checkPassword(stored, in.Password) || !known {
		fail(w, 401, "Invalid email or password")
		return
	}
	id := token(32)
	a.exec("INSERT INTO sessions VALUES(?,?,?)", hash(id), email, now()+86400)
	http.SetCookie(w, &http.Cookie{Name: "session", Value: id, Path: "/", HttpOnly: true, Secure: !a.local, SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(24 * time.Hour)})
	reply(w, true)
}

// Only these types may be shown inside the portal. Everything else, including
// HTML and SVG, is always an attachment. The frame-ancestors override lets the
// portal embed a PDF; no other page may.
var inlineTypes = map[string]string{
	".pdf": "application/pdf", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
}

func serveFile(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	// Results can be large: allow slow connections more than the default write timeout.
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	if ct, ok := inlineTypes[strings.ToLower(path.Ext(name))]; ok && r.URL.Query().Get("inline") == "1" {
		h.Set("Content-Type", ct)
		h.Set("Content-Disposition", "inline")
		h.Set("Content-Security-Policy", "frame-ancestors 'self'")
		w.Write(data)
		return
	}
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Write(data)
}

// clientIP is the address used for rate limiting. Behind a reverse proxy every
// request comes from the proxy, so CLIENT_IP_HEADER names the header the proxy
// sets (X-Forwarded-For, X-Real-IP, CF-Connecting-IP). It is only believed when
// the request really arrives from a loopback or private address, and for a list
// the last entry is used because that is the one the trusted proxy appended.
func (a *App) clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	peer := net.ParseIP(host)
	if a.ipHeader == "" || peer == nil || !(peer.IsLoopback() || peer.IsPrivate()) {
		return host
	}
	parts := strings.Split(r.Header.Get(a.ipHeader), ",")
	if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
		return ip.String()
	}
	return host
}
