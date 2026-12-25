package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Remote Magma, web side. Magma is commercial and not installed here. A client
// on a machine that has it connects to these routes, takes one task (a Magma
// file) at a time, runs it and returns the output file.
//
// The worker, which talks to the job container, is the other half
// (magma_worker.go). The two processes meet in the table magma_tasks and poke
// each other through two pipes (see wake.go):
//
//	magma         a task is waiting for a machine
//	magma_answer  a task has ended
//
// The worker inserts a task and deletes it as soon as no job waits for it any
// more, so a missing row means "cancelled". The states are
//
//	queued -> assigned -> done | failed
//
// and assigned goes back to queued when the machine is lost.
const magmaSchema = `
 CREATE TABLE IF NOT EXISTS magma_clients(id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, created INTEGER, seen INTEGER NOT NULL DEFAULT 0, done INTEGER NOT NULL DEFAULT 0, poll INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS magma_tasks(id INTEGER PRIMARY KEY AUTOINCREMENT, hash TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'queued', waiting INTEGER NOT NULL DEFAULT 1, client INTEGER NOT NULL DEFAULT 0, attempts INTEGER NOT NULL DEFAULT 0, beat INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', code BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS magma_answers(hash TEXT PRIMARY KEY, used INTEGER NOT NULL, answer BLOB NOT NULL);`

const (
	magmaCodeBytes   = 8 << 20
	magmaAnswerBytes = 32 << 20
	magmaErrorBytes  = 8 << 10
	magmaCacheBytes  = 512 << 20
	magmaAttempts    = 3  // how often one task is handed out
	magmaSilent      = 60 // seconds without a sign of life until a machine counts as gone
	magmaClientLimit = 20
	magmaTransfer    = 5 * time.Minute // for sending a task or receiving a result
)

// Variables only so that tests need not wait.
var (
	magmaHold = 50 * time.Second // how long a request for work is held open
	magmaTick = 15 * time.Second // sign of life while waiting, and the fallback for a lost poke
)

func (a *App) startMagmaWeb() {
	a.magmaWake = newWaker()
	if err := listen(a.dir, "magma", a.magmaWake.notify); err != nil {
		log.Printf("Magma pipe unavailable, falling back to polling: %v", err)
	}
}

func (a *App) magmaRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /magma/v1/task", a.magmaClient(a.magmaNext))
	m.HandleFunc("GET /magma/v1/task/{id}", a.magmaClient(a.magmaAlive))
	m.HandleFunc("POST /magma/v1/task/{id}/result", a.magmaClient(a.magmaResult))
	m.HandleFunc("POST /magma/v1/task/{id}/error", a.magmaClient(a.magmaError))
}

// magmaClient admits a machine by its token. Only the SHA-256 of the random
// 32 byte token is stored, and the lookup compares hashes, so its timing says
// nothing about a valid token.
func (a *App) magmaClient(h func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		c := a.one("SELECT id FROM magma_clients WHERE hash=?", hash(bearer))
		if c == nil {
			fail(w, 401, "Unknown token")
			return
		}
		id := c["id"].(int64)
		a.magmaSeen(id)
		h(w, r, id)
	}
}
func (a *App) magmaSeen(client int64) {
	a.exec("UPDATE magma_clients SET seen=? WHERE id=?", now(), client)
}
func (a *App) magmaConnected() bool {
	return a.one("SELECT id FROM magma_clients WHERE seen>? LIMIT 1", now()-magmaSilent) != nil
}

// allow replaces the server's short timeouts for this one request.
func allow(w http.ResponseWriter, d time.Duration) {
	c := http.NewResponseController(w)
	c.SetReadDeadline(time.Now().Add(d))
	c.SetWriteDeadline(time.Now().Add(d))
}

// magmaNext holds the request until there is a task. A machine works on one
// task at a time, so a task it still holds was abandoned. If its last
// connection broke unnoticed, two requests may be open: only the newest one
// (numbered by magma_clients.poll) can take a task.
func (a *App) magmaNext(w http.ResponseWriter, r *http.Request, client int64) {
	allow(w, magmaHold+magmaTransfer)
	row := a.one("UPDATE magma_clients SET poll=poll+1 WHERE id=? RETURNING poll", client)
	if row == nil {
		fail(w, 401, "Unknown token")
		return
	}
	a.requeueMagma(client)
	end := time.NewTimer(magmaHold)
	defer end.Stop()
	tick := time.NewTicker(magmaTick)
	defer tick.Stop()
	for r.Context().Err() == nil {
		wake := a.magmaWake.C()
		if task := a.claimMagma(client, row["poll"].(int64)); task != nil {
			a.sendMagma(w, client, task)
			return
		}
		select {
		case <-wake:
		case <-tick.C:
			a.magmaSeen(client)
			a.requeueMagma(0)
		case <-end.C:
			w.WriteHeader(204)
			return
		case <-r.Context().Done():
		}
	}
}

func (a *App) claimMagma(client, poll int64) map[string]any {
	return a.one(`UPDATE magma_tasks SET state='assigned',client=?1,beat=?2,attempts=attempts+1
 WHERE id=(SELECT id FROM magma_tasks WHERE state='queued' ORDER BY id LIMIT 1)
 AND EXISTS(SELECT 1 FROM magma_clients WHERE id=?1 AND poll=?3) RETURNING id,code,attempts`, client, now(), poll)
}

// sendMagma hands the task over. The time limit is the full job limit, because
// a task may be shared with a job that started later. When nobody waits any
// more the machine learns it from its next keep-alive.
func (a *App) sendMagma(w http.ResponseWriter, client int64, task map[string]any) {
	code := task["code"].([]byte)
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.Itoa(len(code)))
	h.Set("X-Task-Id", strconv.FormatInt(task["id"].(int64), 10))
	h.Set("X-Time-Limit", strconv.Itoa(int(jobTimeout/time.Second)))
	_, err := w.Write(code)
	if err == nil {
		err = http.NewResponseController(w).Flush()
	}
	if err != nil {
		// It never arrived, so this does not count as an attempt.
		a.exec("UPDATE magma_tasks SET state='queued',attempts=attempts-1 WHERE id=? AND client=? AND attempts=? AND state='assigned'", task["id"], client, task["attempts"])
		a.wakeMagma()
	}
}

// requeueMagma puts the tasks of lost machines back into the queue: those of
// the given client (0 for none) and those without a sign of life. Both
// processes call it, so it also works when no machine is left.
func (a *App) requeueMagma(client int64) {
	res := a.exec(`UPDATE magma_tasks SET client=0,state=CASE WHEN attempts<? THEN 'queued' ELSE 'failed' END,note=?
 WHERE state='assigned' AND (client=? OR beat<?)`, magmaAttempts, fmt.Sprintf("The Magma machine was lost %d times while working on this.", magmaAttempts), client, now()-magmaSilent)
	if n, _ := res.RowsAffected(); n > 0 {
		a.wakeMagma()
		a.wakeMagmaAnswer()
	}
}

// keepMagma records a sign of life for a task and reports whether the client
// should still work on it.
func (a *App) keepMagma(r *http.Request, client, beat int64) bool {
	n, _ := a.exec("UPDATE magma_tasks SET beat=? WHERE id=? AND client=? AND state='assigned'", beat, r.PathValue("id"), client).RowsAffected()
	return n == 1
}
func magmaGone(w http.ResponseWriter) { fail(w, 410, "This task is no longer wanted") }

func (a *App) magmaAlive(w http.ResponseWriter, r *http.Request, client int64) {
	if !a.keepMagma(r, client, now()) {
		magmaGone(w)
	}
}

func (a *App) magmaResult(w http.ResponseWriter, r *http.Request, client int64) {
	// No keep-alive is needed during the upload, so look ahead by its limit.
	if !a.keepMagma(r, client, now()+int64(magmaTransfer/time.Second)) {
		magmaGone(w)
		return
	}
	allow(w, magmaTransfer)
	answer, err := io.ReadAll(r.Body) // routes() bounds the body
	if err != nil {
		a.keepMagma(r, client, now())
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(w, 413, "The result is larger than "+strconv.Itoa(magmaAnswerBytes>>20)+" MiB")
		} else {
			fail(w, 400, "Incomplete result")
		}
		return
	}
	problem := ""
	if len(answer) == 0 {
		problem = "Magma returned an empty output file."
	}
	if !a.finishMagma(r.PathValue("id"), client, answer, problem) {
		magmaGone(w)
	}
}

func (a *App) magmaError(w http.ResponseWriter, r *http.Request, client int64) {
	text, _ := io.ReadAll(io.LimitReader(r.Body, magmaErrorBytes))
	if !a.finishMagma(r.PathValue("id"), client, nil, "The Magma machine reported: "+plainText(text)) {
		magmaGone(w)
	}
}

// plainText keeps line breaks but no other control characters.
func plainText(b []byte) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && c != '\n' && c != '\t' {
			return -1
		}
		return c
	}, strings.ToValidUTF8(string(b), "?")))
}

// finishMagma ends a task, with an answer or with a problem for the job's
// owner. It reports false when the task is not the client's any more. Magma's
// answers differ between runs, so the first one for a file is kept for good
// and later ones are ignored. The least recently used ones go when all answers
// together exceed magmaCacheBytes.
func (a *App) finishMagma(id string, client int64, answer []byte, problem string) bool {
	state := "done"
	if problem != "" {
		state = "failed"
	}
	tx, err := a.db.Begin()
	check(err)
	defer tx.Rollback()
	var key string
	err = tx.QueryRow("UPDATE magma_tasks SET state=?,note=?,code=x'' WHERE id=? AND client=? AND state='assigned' RETURNING hash", state, problem, id, client).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	check(err)
	if problem == "" {
		_, err = tx.Exec("INSERT OR IGNORE INTO magma_answers(hash,used,answer) VALUES(?,?,?)", key, now(), answer)
		check(err)
		_, err = tx.Exec("UPDATE magma_clients SET done=done+1 WHERE id=?", client)
		check(err)
		check(trimMagma(tx, magmaCacheBytes))
	}
	check(tx.Commit())
	a.wakeMagmaAnswer()
	return true
}
func trimMagma(tx *sql.Tx, limit int) error {
	_, err := tx.Exec(`DELETE FROM magma_answers WHERE hash IN (SELECT hash FROM
 (SELECT hash,SUM(length(answer)) OVER (ORDER BY used DESC,rowid DESC) AS total FROM magma_answers) WHERE total>?)`, limit)
	return err
}

// magmaAdmin adds and removes machines. The token is shown once, here.
func (a *App) magmaAdmin(w http.ResponseWriter, path string, in Input) {
	if path == "magma_remove" {
		a.exec("DELETE FROM magma_clients WHERE id=?", in.ID)
		a.requeueMagma(in.ID)
		reply(w, true)
		return
	}
	name := cut(plainText([]byte(in.Name)), 80)
	if name == "" {
		fail(w, 400, "Enter a name for the machine")
		return
	}
	if a.one("SELECT count(*) AS n FROM magma_clients")["n"].(int64) >= magmaClientLimit {
		fail(w, 409, fmt.Sprintf("Up to %d machines can be registered. Remove an old one first.", magmaClientLimit))
		return
	}
	secret := token(32)
	a.exec("INSERT INTO magma_clients(name,hash,created) VALUES(?,?,?)", name, hash(secret), now())
	reply(w, map[string]any{"token": secret})
}
func (a *App) magmaClients() []map[string]any {
	return a.list("SELECT id,name,created,seen,done,seen>? AS connected FROM magma_clients ORDER BY name,id", now()-magmaSilent)
}

// Either process may poke either pipe.
func (a *App) wakeMagma()       { poke(a.dir, "magma") }
func (a *App) wakeMagmaAnswer() { poke(a.dir, "magma_answer") }
