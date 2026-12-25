package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Interactive sessions. Every run is an ordinary job (so the queue, sandbox
// and limits are shared) that is linked to a workspace, hidden from the Jobs
// list and never e-mailed.
const (
	maxWorkspaces = 15
	maxRunsPerDay = 100
	liveChunk     = 128 << 10
	defaultCode   = "-v 2 -define S -set -here \"2,3,5,7,11,13\" -end\n-print_symbols\n"
)

func queryID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	return id
}
func (a *App) engineUp() bool {
	row := a.one("SELECT worker_seen FROM settings")
	seen, _ := row["worker_seen"].(int64)
	return seen > now()-engineFresh
}

// workerLimits returns what the worker reported at start-up, or nil when no
// worker has run yet.
func (a *App) workerLimits() any {
	raw, _ := a.one("SELECT worker_limits FROM settings")["worker_limits"].(string)
	var l map[string]any
	if json.Unmarshal([]byte(raw), &l) != nil {
		return nil
	}
	return l
}
func validCode(s string) bool {
	return len(s) <= maxSource && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func (a *App) workspaceFiles(id int64) []File {
	var files []File
	for _, row := range a.list("SELECT name,data FROM workspace_files WHERE ws=? ORDER BY name", id) {
		data, _ := row["data"].([]byte)
		files = append(files, File{row["name"].(string), data})
	}
	return files
}

// workspaceAPI serves the session endpoints. It reports whether the path was one of them.
func (a *App) workspaceAPI(w http.ResponseWriter, r *http.Request, path string, in Input, email string) bool {
	owned := func(id int64) map[string]any {
		return a.one("SELECT id,title,code,created,updated FROM workspaces WHERE id=? AND email=?", id, email)
	}
	switch path {
	case "workspaces":
		reply(w, a.list(`SELECT id,title,created,updated,
 (SELECT state FROM jobs WHERE ws=workspaces.id ORDER BY id DESC LIMIT 1) AS last,
 (SELECT count(*) FROM jobs WHERE ws=workspaces.id) AS runs
 FROM workspaces WHERE email=? ORDER BY updated DESC,id DESC`, email))
	case "workspace":
		id := queryID(r)
		ws := owned(id)
		if ws == nil {
			fail(w, 404, "Session not found")
			return true
		}
		ws["files"] = a.list("SELECT name,length(data) AS size FROM workspace_files WHERE ws=? ORDER BY name", id)
		ws["runs"] = a.list("SELECT id,state,created,started,ended,note FROM jobs WHERE ws=? ORDER BY id DESC LIMIT 30", id)
		ws["engine"] = a.engineUp()
		makefiles := []makefileInfo{}
		for _, f := range ws["files"].([]map[string]any) {
			if name := f["name"].(string); isMakefile(name) {
				if row := a.one("SELECT data FROM workspace_files WHERE ws=? AND name=?", id, name); row != nil {
					data, _ := row["data"].([]byte)
					makefiles = append(makefiles, describeMakefile(File{name, data}))
				}
			}
		}
		ws["makefiles"] = makefiles
		reply(w, ws)
	case "wsfile":
		row := a.one("SELECT name,data FROM workspace_files WHERE ws=(SELECT id FROM workspaces WHERE id=? AND email=?) AND name=?", queryID(r), email, r.URL.Query().Get("name"))
		if row == nil {
			fail(w, 404, "File not found")
			return true
		}
		serveFile(w, r, row["name"].(string), row["data"].([]byte))
	case "run":
		a.liveRun(w, r, email)
	case "ws_new":
		if a.one("SELECT count(*) AS n FROM workspaces WHERE email=?", email)["n"].(int64) >= maxWorkspaces {
			fail(w, 409, fmt.Sprintf("You can keep up to %d sessions. Delete an old one first.", maxWorkspaces))
			return true
		}
		title := "Untitled session"
		if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
			title = cut(strings.TrimSpace(*in.Title), 80)
		}
		res := a.exec("INSERT INTO workspaces(email,title,code,created,updated) VALUES(?,?,?,?,?)", email, title, defaultCode, now(), now())
		id, _ := res.LastInsertId()
		reply(w, map[string]any{"id": id})
	case "ws_save":
		if owned(in.ID) == nil || (in.Code != nil && !validCode(*in.Code)) {
			fail(w, 400, "Invalid session change")
			return true
		}
		if in.Title != nil {
			title := cut(strings.TrimSpace(*in.Title), 80)
			if title == "" {
				title = "Untitled session"
			}
			a.exec("UPDATE workspaces SET title=?,updated=? WHERE id=?", title, now(), in.ID)
		}
		if in.Code != nil {
			a.exec("UPDATE workspaces SET code=?,updated=? WHERE id=?", *in.Code, now(), in.ID)
		}
		reply(w, true)
	case "ws_delete":
		if owned(in.ID) == nil {
			fail(w, 404, "Session not found")
			return true
		}
		tx, err := a.db.Begin()
		check(err)
		defer tx.Rollback()
		_, err = tx.Exec("DELETE FROM jobs WHERE ws=? AND email=?", in.ID, email)
		check(err)
		_, err = tx.Exec("DELETE FROM workspaces WHERE id=?", in.ID)
		check(err)
		check(tx.Commit())
		reply(w, true)
	case "ws_upload":
		if owned(in.ID) == nil {
			fail(w, 404, "Session not found")
			return true
		}
		data, err := base64.StdEncoding.DecodeString(in.Data)
		if err != nil || !safeName(in.Name) {
			fail(w, 400, "Use a plain file name without folders or a leading dot.")
			return true
		}
		tx, err := a.db.Begin()
		check(err)
		defer tx.Rollback()
		rows, err := tx.Query("SELECT name,length(data) FROM workspace_files WHERE ws=?", in.ID)
		check(err)
		count, total := 0, len(data)
		for rows.Next() {
			var name string
			var size int
			check(rows.Scan(&name, &size))
			if !strings.EqualFold(name, in.Name) {
				count++
				total += size
			}
		}
		check(rows.Close())
		if count >= maxInputFiles || total > inputLimit {
			fail(w, 409, fmt.Sprintf("Use up to %d uniquely named files (4 MiB total), without paths or hidden files.", maxInputFiles))
			return true
		}
		_, err = tx.Exec("DELETE FROM workspace_files WHERE ws=? AND lower(name)=lower(?)", in.ID, in.Name)
		check(err)
		_, err = tx.Exec("INSERT INTO workspace_files(ws,name,data) VALUES(?,?,?)", in.ID, in.Name, data)
		check(err)
		_, err = tx.Exec("UPDATE workspaces SET updated=? WHERE id=?", now(), in.ID)
		check(err)
		check(tx.Commit())
		reply(w, true)
	case "ws_rmfile":
		if owned(in.ID) == nil {
			fail(w, 404, "Session not found")
			return true
		}
		a.exec("DELETE FROM workspace_files WHERE ws=? AND name=?", in.ID, in.Name)
		reply(w, true)
	case "ws_run":
		a.startRun(w, in, email, owned(in.ID))
	default:
		return false
	}
	return true
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// makeCommand is the MAKE line for one target. A file name may hold spaces but
// never a quotation mark (see safeName).
func makeCommand(file, target string) string {
	if file == "" {
		return "MAKE " + target
	}
	if strings.IndexFunc(file, unicode.IsSpace) >= 0 || strings.ContainsAny(file, "'#") {
		file = `"` + file + `"`
	}
	return "MAKE -f " + file + " " + target
}

func (a *App) startRun(w http.ResponseWriter, in Input, email string, ws map[string]any) {
	if ws == nil {
		fail(w, 404, "Session not found")
		return
	}
	code := ws["code"].(string)
	if in.Target != "" {
		// Run one target and leave the saved code alone.
		if !targetName.MatchString(in.Target) || (in.File != "" && !safeName(in.File)) {
			fail(w, 400, "Choose a target of a makefile in this session.")
			return
		}
		code = makeCommand(in.File, in.Target)
	} else if in.Code != nil {
		if !validCode(*in.Code) {
			fail(w, 400, fmt.Sprintf("Use valid UTF-8 text up to %d KiB without NUL characters.", maxSource>>10))
			return
		}
		code = *in.Code
	}
	files := a.workspaceFiles(in.ID)
	plan, err := parsePipeline(code, files...)
	switch {
	case err != nil:
		fail(w, 400, err.Error())
		return
	case plan.Estimate > jobTimeout:
		fail(w, 400, "Estimated runtime "+plan.Estimate.String()+" exceeds the "+strconv.Itoa(jobMinutes)+"-minute job limit.")
		return
	}
	tx, e := a.db.Begin()
	check(e)
	defer tx.Rollback()
	var paused, active, today int
	check(tx.QueryRow(`SELECT (SELECT paused FROM settings),
 count(CASE WHEN state IN ('queued','running') THEN 1 END),count(CASE WHEN created>=? THEN 1 END)
 FROM jobs WHERE email=? AND ws IS NOT NULL`, now()-86400, email).Scan(&paused, &active, &today))
	switch {
	case paused != 0:
		fail(w, 409, "The queue is paused by an administrator.")
		return
	case active > 0:
		fail(w, 409, "You already have a run in progress. Stop it or wait for it to finish.")
		return
	case today >= maxRunsPerDay:
		fail(w, 409, fmt.Sprintf("Limit reached. Up to %d session runs per 24 hours.", maxRunsPerDay))
		return
	}
	if in.Target == "" {
		_, e = tx.Exec("UPDATE workspaces SET code=? WHERE id=?", code, in.ID)
		check(e)
	}
	_, e = tx.Exec("UPDATE workspaces SET updated=? WHERE id=?", now(), in.ID)
	check(e)
	res, e := tx.Exec("INSERT INTO jobs(email,title,command,state,created,ws,delivery) VALUES(?,?,?,'queued',?,?,'skipped')", email, ws["title"], code, now(), in.ID)
	check(e)
	job, e := res.LastInsertId()
	check(e)
	if len(files) > 0 {
		_, e = tx.Exec("INSERT INTO inputs(job,data) VALUES(?,?)", job, encodeInputs(files))
		check(e)
	}
	check(tx.Commit())
	a.wakeWorker()
	reply(w, map[string]any{"run": job})
}

// liveRun returns the part of a run's output after byte offset `from`. The
// worker keeps jobs.output current while the run is in progress.
func (a *App) liveRun(w http.ResponseWriter, r *http.Request, email string) {
	id := queryID(r)
	from, _ := strconv.Atoi(r.URL.Query().Get("from"))
	j := a.one("SELECT id,state,note,created,started,ended,files,length(CAST(output AS BLOB)) AS total FROM jobs WHERE id=? AND email=? AND ws IS NOT NULL", id, email)
	if j == nil {
		fail(w, 404, "Run not found")
		return
	}
	total := int(j["total"].(int64))
	reset := from < 0 || from > total
	if reset {
		from = 0
	}
	var chunk []byte
	if total > from {
		row := a.one("SELECT substr(CAST(output AS BLOB),?,?) AS c FROM jobs WHERE id=?", from+1, liveChunk, id)
		chunk, _ = row["c"].([]byte)
	}
	// Never split a multi-byte character between two polls.
	for k := 1; k <= 3 && k <= len(chunk); k++ {
		if utf8.RuneStart(chunk[len(chunk)-k]) {
			if !utf8.FullRune(chunk[len(chunk)-k:]) {
				chunk = chunk[:len(chunk)-k]
			}
			break
		}
	}
	names := []string{}
	for _, f := range decode(j["files"]) {
		names = append(names, f.Name)
	}
	reply(w, map[string]any{
		"id": id, "state": j["state"], "note": j["note"], "created": j["created"], "started": j["started"], "ended": j["ended"],
		"total": total, "reset": reset, "next": from + len(chunk), "chunk": string(chunk), "files": names, "engine": a.engineUp(),
	})
}
