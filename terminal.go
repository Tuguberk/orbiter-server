package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"sync"
)

// Keep only a preview in jobs.output. Independent compressed blocks allow a
// download without holding a large log or a SQLite read lock for the whole job.
const previewBytes = 256 << 10
const mailLogBytes = 12 << 20

type transcript struct {
	app     *App
	job     int64
	part    int
	pending bytes.Buffer
	preview bytes.Buffer
	mu      sync.Mutex
	dirty   bool
}

// pushLive publishes the preview to jobs.output so the portal can follow a run.
func (t *transcript) pushLive() {
	t.mu.Lock()
	if !t.dirty {
		t.mu.Unlock()
		return
	}
	t.dirty = false
	s := t.preview.String()
	t.mu.Unlock()
	t.app.exec("UPDATE jobs SET output=? WHERE id=? AND state='running'", s, t.job)
}

func (t *transcript) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.dirty = true
	n := len(p)
	if t.preview.Len() < previewBytes {
		t.preview.Write(p[:min(n, previewBytes-t.preview.Len())])
	}
	for len(p) > 0 {
		take := min(len(p), previewBytes-t.pending.Len())
		t.pending.Write(p[:take])
		p = p[take:]
		if t.pending.Len() == previewBytes {
			t.flush()
		}
	}
	return n, nil
}
func (t *transcript) flush() {
	if t.pending.Len() == 0 {
		return
	}
	var block bytes.Buffer
	gz := gzip.NewWriter(&block)
	_, e := gz.Write(t.pending.Bytes())
	check(e)
	check(gz.Close())
	t.app.exec("INSERT INTO terminal(job,part,data) VALUES(?,?,?)", t.job, t.part, block.Bytes())
	t.part++
	t.pending.Reset()
}

func (a *App) writeTerminal(id int64, dst io.Writer) error {
	for part := 0; ; part++ {
		row := a.one("SELECT data FROM terminal WHERE job=? AND part=?", id, part)
		if row == nil {
			if part == 0 {
				if o := a.one("SELECT output FROM jobs WHERE id=?", id); o != nil {
					_, e := io.WriteString(dst, o["output"].(string))
					return e
				}
			}
			return nil
		}
		gz, e := gzip.NewReader(bytes.NewReader(row["data"].([]byte)))
		if e != nil {
			return e
		}
		_, e = io.Copy(dst, gz)
		gz.Close()
		if e != nil {
			return e
		}
	}
}

func (a *App) terminalDownload(w http.ResponseWriter, id int64) {
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"orbiter-%d-output.txt\"", id))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if a.writeTerminal(id, w) != nil {
		panic(http.ErrAbortHandler)
	}
}

func (a *App) terminalMail(j map[string]any, body string, files []File) (string, []File) {
	id := j["id"].(int64)
	var out bounded
	out.max = mailLogBytes
	if err := a.writeTerminal(id, &out); err != nil {
		// Very verbose sessions may exceed the email budget. Compress the full log
		// and keep the authenticated portal download even when it cannot be mailed.
		packed := &bounded{max: mailLogBytes}
		gz := gzip.NewWriter(packed)
		e := a.writeTerminal(id, gz)
		closeErr := gz.Close()
		if e == nil && closeErr == nil {
			return body + "\nFull terminal output attached as gzip.", append(files, File{logName(files, "output.txt.gz"), packed.buf.Bytes()})
		}
		return body + "\nThe terminal log exceeds the email attachment limit. Sign in using the link above and download the full output within 7 days.", files
	}
	if out.buf.Len() == 0 {
		return body, files
	}
	if out.buf.Len() <= 3000 && j["state"] == "succeeded" {
		return body + "\n\n" + out.buf.String(), files
	}
	return body + "\nFull terminal output attached.", append(files, File{logName(files, "output.txt"), out.buf.Bytes()})
}

func logName(files []File, name string) string {
	for {
		conflict := false
		for _, file := range files {
			if file.Name == name {
				conflict = true
				break
			}
		}
		if !conflict {
			return name
		}
		name = "terminal-" + name
	}
}
