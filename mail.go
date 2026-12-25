package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type File struct {
	Name string `json:"filename"`
	Data []byte `json:"content"`
}

func decode(b any) []File {
	var files []File
	if raw, ok := b.([]byte); ok && len(raw) > 0 {
		check(json.Unmarshal(raw, &files))
	}
	return files
}

type Mail struct {
	ID, From, Subject, Text string
	HTML                    string `json:"html"`
	To                      []string
	ReceivedFor             []string `json:"received_for"`
	CC, BCC                 []string
	MID                     string `json:"message_id"`
	Headers                 map[string]string
	Attachments             []json.RawMessage
}

type resendStatus int

func (s resendStatus) Error() string { return fmt.Sprintf("Resend status %d", int(s)) }

// limitError is Resend answering 429: either a short rate limit or the daily or
// monthly quota of the plan. The message is not lost, sending just has to wait.
type limitError struct{ name string }

func (e limitError) Error() string { return "Resend limit: " + e.name }

// until is when sending may be tried again.
func (e limitError) until() int64 {
	switch e.name {
	case "daily_quota_exceeded":
		return (now()/86400+1)*86400 + 60 // the quota resets at midnight UTC
	case "monthly_quota_exceeded":
		return now() + 6*3600
	}
	return now() + 10 // rate limit
}

func (a *App) resend(method, path string, payload any, id string, result any) error {
	var body io.Reader
	if payload != nil {
		b, e := json.Marshal(payload)
		if e != nil {
			return e
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequest(method, a.api+path, body)
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+a.key)
	req.Header.Set("Content-Type", "application/json")
	if id != "" {
		req.Header.Set("Idempotency-Key", id)
	}
	client := http.Client{Timeout: 90 * time.Second}
	resp, e := client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		if resp.StatusCode == 429 {
			var e struct {
				Name string `json:"name"`
			}
			json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
			return limitError{e.Name}
		}
		return resendStatus(resp.StatusCode)
	}
	// A fetched message holds its text twice, plain and as HTML, and JSON escapes
	// make both longer.
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(result)
}
func (a *App) send(to string, cc []string, subject, text string, files []File, id string, extra map[string]string) error {
	if a.local {
		log.Printf("Local mail preview %s, %d attachments", subject, len(files))
		return nil
	}
	headers := map[string]string{"Auto-Submitted": "auto-generated"}
	for k, v := range extra {
		headers[k] = v
	}
	body := map[string]any{"from": a.from, "to": []string{to}, "subject": subject, "text": text, "headers": headers}
	if len(cc) > 0 {
		body["cc"] = cc
	}
	if len(files) > 0 {
		body["attachments"] = files
	}
	var resp struct{ ID string }
	err := a.resend("POST", "/emails", body, id, &resp)
	if err == nil && resp.ID == "" {
		return fmt.Errorf("missing Resend id")
	}
	return err
}
func (a *App) verified(h http.Header, raw []byte) bool {
	ts, id := h.Get("svix-timestamp"), h.Get("svix-id")
	t, e := strconv.ParseInt(ts, 10, 64)
	if e != nil || t < now()-300 || t > now()+300 || id == "" {
		return false
	}
	key, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(a.secret, "whsec_"))
	if e != nil || len(key) < 16 {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + ts + "."))
	mac.Write(raw)
	for _, sig := range strings.Fields(h.Get("svix-signature")) {
		if s, ok := strings.CutPrefix(sig, "v1,"); ok {
			b, e := base64.StdEncoding.DecodeString(s)
			if e == nil && hmac.Equal(b, mac.Sum(nil)) {
				return true
			}
		}
	}
	return false
}

var emailID = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

func (a *App) receive(w http.ResponseWriter, r *http.Request) {
	b, e := io.ReadAll(r.Body)
	if e != nil || !a.verified(r.Header, b) || a.local {
		fail(w, 401, "Invalid signature")
		return
	}
	var event struct {
		Type string
		Data struct {
			ID string `json:"email_id"`
		}
	}
	if json.Unmarshal(b, &event) != nil {
		fail(w, 400, "Invalid event")
		return
	}
	if event.Type != "email.received" {
		w.WriteHeader(204)
		return
	}
	id := event.Data.ID
	log.Printf("Webhook: e-mail %s received", id)
	if !emailID.MatchString(id) {
		fail(w, 400, "Invalid ID")
		return
	}
	if a.one("SELECT id FROM receipts WHERE id=?", id) != nil {
		w.WriteHeader(204)
		return
	}
	var m Mail
	if a.resend("GET", "/emails/receiving/"+id, nil, "", &m) != nil || m.ID != id {
		fail(w, 502, "Email retrieval failed")
		return
	}
	if err := a.ingest(m); err != nil {
		fail(w, 502, "Email attachment retrieval failed")
		return
	}
	w.WriteHeader(204)
}

// A message may also quote earlier ones or repeat its text as HTML, so it may be
// larger than the job in it. A job over its own limit is answered with an error.
const maxMailText = 4 * maxSource

func (a *App) ingest(m Mail) (err error) {
	email := address(m.From)
	// The inbox may be one of several recipients (To or CC); everyone else on
	// the message is copied on the answer.
	cc, addressed := a.coRecipients(m, email)
	if email == "" || !addressed || len(m.To)+len(m.CC) > 20 || len(m.Text) > maxMailText || len(m.HTML) > maxMailText {
		log.Printf("Ignored e-mail %s: not addressed to the inbox, too many recipients, or text too long", m.ID)
		return
	}
	// A reply to one of our result e-mails carries its job number in the subject
	// ("Re: [Orbiter #12] succeeded") and continues that job's files.
	cont := continuedJob(m.Subject)
	var references, inReplyTo string
	for k, v := range m.Headers {
		switch strings.ToLower(k) {
		case "auto-submitted":
			if !strings.EqualFold(v, "no") {
				log.Printf("Ignored e-mail %s: auto-submitted message", m.ID)
				return
			}
		case "references":
			references = v
		case "in-reply-to":
			inReplyTo = v
		case "list-id":
			log.Printf("Ignored e-mail %s: mailing list message", m.ID)
			return
		}
	}
	// Ignore unapproved senders before fetching attachments or creating a job.
	if a.one("SELECT 1 FROM users WHERE email=? AND state='approved'", email) == nil {
		log.Printf("Ignored e-mail %s: sender is not an approved member", m.ID)
		return
	}
	// A reply in a conversation with earlier jobs continues the latest of them.
	ids := messageIDs(references + " " + inReplyTo)
	if cont == 0 && len(ids) > 0 {
		cont = a.threadJob(email, ids)
		if cont == 0 {
			log.Printf("Ignored e-mail %s: reply to another conversation", m.ID)
			return
		}
	}
	s := cleanBody(bodyText(m))
	var cmd, title string
	if cont != 0 {
		// Mail clients quote the earlier message, which may mention the markers.
		var ok bool
		if cmd, ok = replyBlock(s); !ok {
			log.Printf("Ignored e-mail %s: no single BEGIN ORBITER / END ORBITER block in the reply", m.ID)
			return
		}
		title = fmt.Sprintf("Continues #%d", cont)
	} else {
		if strings.Count(s, "BEGIN ORBITER") != 1 || strings.Count(s, "END ORBITER") != 1 {
			log.Printf("Ignored e-mail %s: no single BEGIN ORBITER / END ORBITER block", m.ID)
			return
		}
		_, block, ok := strings.Cut("\n"+s, "\nBEGIN ORBITER\n")
		if !ok {
			log.Printf("Ignored e-mail %s: no single BEGIN ORBITER / END ORBITER block", m.ID)
			return
		}
		cmd, _, ok = strings.Cut(block+"\n", "\nEND ORBITER\n")
		if !ok {
			log.Printf("Ignored e-mail %s: no single BEGIN ORBITER / END ORBITER block", m.ID)
			return
		}
		title = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.Subject), "[Orbiter]"))
		if title == "" || len(title) > 160 || strings.ContainsAny(title, "\r\n") {
			title = "Orbiter computation"
		}
	}
	mid := m.MID
	if mid == "" {
		mid = m.ID
	}
	files, err := a.inputs(m)
	if err != nil && !errors.Is(err, errInput) {
		return err
	}
	own := messageIDs(m.MID)
	th := thread{cc: strings.Join(cc, " "), subj: cleanSubject(m.Subject), refs: strings.Join(lastN(append(ids, own...), 20), " ")}
	if len(own) > 0 {
		th.mid = own[0]
	}
	a.enqueueFull(email, title, cmd, 0, m.ID, hash(email+"|"+mid), files, err, cont, th)
	return nil
}

// thread is what is needed to answer inside the sender's conversation.
type thread struct {
	cc   string // other recipients of the incoming message, copied on the answer
	mid  string // Message-ID of the incoming message, used to find the job again
	subj string // its subject without "Re:"
	refs string // References for the reply: the earlier ones plus mid
}

// coRecipients returns the other people on a message (To and CC, without the
// sender and the inbox) and whether the inbox is among its recipients.
func (a *App) coRecipients(m Mail, sender string) (cc []string, addressed bool) {
	seen := map[string]bool{sender: true, a.inbox: true, address(a.from): true}
	for _, list := range [][]string{m.To, m.CC} {
		for _, v := range list {
			switch x := address(v); {
			case x == a.inbox:
				addressed = true
			case x != "" && !seen[x] && len(cc) < 10:
				seen[x] = true
				cc = append(cc, x)
			}
		}
	}
	for _, v := range m.ReceivedFor {
		if address(v) == a.inbox {
			addressed = true // for example a blind copy
		}
	}
	return
}

var messageID = regexp.MustCompile(`<[^<>\s]{1,300}>`)

func messageIDs(s string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, id := range messageID.FindAllString(s, 80) {
		if !seen[id] && len(ids) < 40 {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}
func lastN(s []string, n int) []string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

var rePrefix = regexp.MustCompile(`(?i)^\s*((re|aw|sv)\s*:\s*)+`)

func cleanSubject(s string) string {
	s = strings.TrimSpace(rePrefix.ReplaceAllString(strings.NewReplacer("\r", " ", "\n", " ").Replace(s), ""))
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// threadJob returns the latest job of this sender that was started by one of the
// given messages (or 0). Our replies carry the sender's message ids in References,
// so any later message of the conversation leads back to its jobs.
func (a *App) threadJob(email string, ids []string) int64 {
	args := []any{email}
	marks := make([]string, len(ids))
	for i, id := range ids {
		marks[i], args = "?", append(args, id)
	}
	n, _ := a.one("SELECT max(id) AS id FROM jobs WHERE email=? AND ws IS NULL AND mid IN ("+strings.Join(marks, ",")+")", args...)["id"].(int64)
	return n
}

var jobToken = regexp.MustCompile(`\[Orbiter #([0-9]{1,12})\]`)

// continuedJob returns the job number named in a reply's subject, or 0.
func continuedJob(subject string) int64 {
	m := jobToken.FindStringSubmatch(subject)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	return n
}

// replyBlock reads the command block of a reply: quoted lines are ignored and
// the markers must be alone on their line, so text such as "between BEGIN
// ORBITER and END ORBITER lines" in a quoted result mail does not count.
func replyBlock(text string) (string, bool) {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimLeft(l, " \t"), ">") {
			lines = append(lines, l)
		}
	}
	begin, end, nb, ne := -1, -1, 0, 0
	for i, l := range lines {
		switch strings.TrimSpace(l) {
		case "BEGIN ORBITER":
			begin, nb = i, nb+1
		case "END ORBITER":
			end, ne = i, ne+1
		}
	}
	if nb != 1 || ne != 1 || end < begin {
		return "", false
	}
	return strings.Join(lines[begin+1:end], "\n"), true
}

// carryOver builds the files a continued job starts with: new attachments, then
// the earlier job's results, then its inputs. Earlier PDFs are not carried (they
// are rebuilt from the TeX source). Whatever does not fit is reported.
func carryOver(fresh, results, inputs []File) (all []File, dropped []string) {
	seen, total := map[string]bool{}, 0
	take := func(list []File, skipPDF bool) {
		for _, f := range list {
			low := strings.ToLower(f.Name)
			if seen[low] || (skipPDF && strings.HasSuffix(low, ".pdf")) {
				continue
			}
			seen[low] = true
			if total+len(f.Data) > inputLimit || len(all) >= maxInputFiles {
				dropped = append(dropped, f.Name)
				continue
			}
			total += len(f.Data)
			all = append(all, f)
		}
	}
	take(fresh, false)
	take(results, true)
	take(inputs, false)
	return
}

func continuedTitle(parent int64, title string) string {
	if _, rest, ok := strings.Cut(title, " · "); ok && strings.HasPrefix(title, "Continues #") {
		title = rest
	}
	t := fmt.Sprintf("Continues #%d · %s", parent, title)
	if len(t) > 160 {
		t = t[:157] + "..."
	}
	return t
}
func (a *App) enqueue(email, title, cmd string, parent int64, id, mid string) string {
	return a.enqueueFiles(email, title, cmd, parent, id, mid, nil, nil)
}
func (a *App) enqueueFiles(email, title, cmd string, parent int64, id, mid string, files []File, inputErr error) string {
	return a.enqueueFull(email, title, cmd, parent, id, mid, files, inputErr, 0, thread{})
}

// enqueueFull queues a job. cont is an earlier job of the same user whose files
// the new job continues from (an e-mail reply), or 0.
func (a *App) enqueueFull(email, title, cmd string, parent int64, id, mid string, files []File, inputErr error, cont int64, th thread) string {
	tx, e := a.db.Begin()
	check(e)
	defer tx.Rollback()
	if id != "" {
		res, e := tx.Exec("INSERT OR IGNORE INTO receipts VALUES(?,?,?)", id, mid, now())
		check(e)
		if n, _ := res.RowsAffected(); n != 1 {
			return "Duplicate message"
		}
	}
	var count, waiting, enabled int
	check(tx.QueryRow(`SELECT count(CASE WHEN created>=? THEN 1 END),count(CASE WHEN state='queued' THEN 1 END),
 (SELECT count(*) FROM users,settings WHERE email=? AND state='approved' AND paused=0)
 FROM jobs WHERE email=? AND ws IS NULL`, now()-86400, email, email).Scan(&count, &waiting, &enabled))
	var carried []File
	var contNote, contErr string
	if cont != 0 {
		var prevTitle string
		var results, prevInputs []byte
		e := tx.QueryRow("SELECT title,files FROM jobs WHERE id=? AND email=? AND ws IS NULL AND ended>? AND state IN ('succeeded','partial','failed','timed_out')", cont, email, now()-retentionSeconds).Scan(&prevTitle, &results)
		if e != nil {
			// Same answer for another user's job, an unfinished one and an expired one.
			contErr = fmt.Sprintf("Job #%d is not available. A reply continues one of your finished jobs for up to 7 days. Send a new message instead.", cont)
			var running int
			check(tx.QueryRow("SELECT count(*) FROM jobs WHERE id=? AND email=? AND ws IS NULL AND ended IS NULL", cont, email).Scan(&running))
			if running > 0 {
				contErr = fmt.Sprintf("Job #%d has not finished yet. Reply again when its result arrives.", cont)
			}
		} else {
			if e := tx.QueryRow("SELECT data FROM inputs WHERE job=?", cont).Scan(&prevInputs); e != nil && !errors.Is(e, sql.ErrNoRows) {
				check(e)
			}
			var dropped []string
			carried, dropped = carryOver(files, decode(results), decode(prevInputs))
			title = continuedTitle(cont, prevTitle)
			names := inputNames(carried)
			if len(names) > 20 {
				names = append(names[:20], fmt.Sprintf("and %d more", len(names)-20))
			}
			contNote = fmt.Sprintf("Continuing from job #%d. Files available: %s.", cont, strings.Join(names, ", "))
			if len(names) == 0 {
				contNote = fmt.Sprintf("Continuing from job #%d. It left no files.", cont)
			}
			if len(dropped) > 0 {
				contNote += fmt.Sprintf(" Not carried over (4 MiB or 50 file limit): %s.", strings.Join(dropped[:min(len(dropped), 5)], ", "))
			}
		}
	}
	msg := ""
	switch {
	case enabled == 0:
		msg = "Service paused or user inactive"
	case count >= 10 || waiting >= 2:
		msg = "Limit reached. Up to 10 jobs per 24 hours and two waiting jobs."
	case inputErr != nil:
		msg = inputErr.Error()
	case contErr != "":
		msg = contErr
	default:
		// MAKE lines need the input files the job will have.
		available := files
		if cont != 0 {
			available = carried
		} else if parent != 0 {
			var data []byte
			if e := tx.QueryRow("SELECT data FROM inputs WHERE job=?", parent).Scan(&data); e != nil && !errors.Is(e, sql.ErrNoRows) {
				check(e)
			}
			available = decode(data)
		}
		plan, err := parsePipeline(cmd, available...)
		if err != nil {
			msg = err.Error()
		} else if plan.Estimate > jobTimeout {
			msg = "Not started. Estimated runtime " + plan.Estimate.String() + " exceeds the " + strconv.Itoa(jobMinutes) + "-minute job limit."
		}
	}
	if msg != "" {
		if id != "" && count < 12 {
			_, e = tx.Exec("INSERT INTO jobs(email,title,state,command,created,ended,note,delivery,subj,refs,cc) VALUES(?,?,'failed','',?,?,?,'pending',?,?,?)", email, title, now(), now(), msg, th.subj, th.refs, th.cc)
			check(e)
		}
	} else {
		res, e := tx.Exec("INSERT INTO jobs(email,title,command,state,created,parent,cont,note,mid,subj,refs,cc) VALUES(?,?,?,'queued',?,NULLIF(?,0),NULLIF(?,0),?,NULLIF(?,''),?,?,?)", email, title, cmd, now(), parent, cont, contNote, th.mid, th.subj, th.refs, th.cc)
		check(e)
		job, e := res.LastInsertId()
		check(e)
		if parent != 0 {
			var current string
			if e = tx.QueryRow("SELECT command FROM jobs WHERE id=? AND email=? AND ended>?", parent, email, now()-retentionSeconds).Scan(&current); e != nil || current == "" || current != cmd {
				return "Original job expired"
			}
			_, e = tx.Exec("INSERT INTO inputs(job,data) SELECT ?,data FROM inputs WHERE job=?", job, parent)
			check(e)
		} else if cont != 0 {
			if len(carried) > 0 {
				_, e = tx.Exec("INSERT INTO inputs(job,data) VALUES(?,?)", job, encodeInputs(carried))
				check(e)
			}
		} else if len(files) > 0 {
			_, e = tx.Exec("INSERT INTO inputs(job,data) VALUES(?,?)", job, encodeInputs(files))
			check(e)
		}
	}
	check(tx.Commit())
	if msg == "" {
		a.wakeWorker()
	} else {
		a.kickDeliver() // the failure notice is a delivery too
	}
	return msg
}
func (a *App) cleanup() {
	for _, table := range []string{"sessions", "limits"} {
		a.exec("DELETE FROM "+table+" WHERE expires<=?", now())
	}
	a.exec("DELETE FROM receipts WHERE created<?", now()-30*86400)
	cutoff := now() - retentionSeconds
	a.exec("UPDATE jobs SET command='',files=NULL,output='',delivery=CASE WHEN delivery='pending' THEN 'failed' ELSE delivery END WHERE ended<=? AND (files IS NOT NULL OR command!='' OR output!='')", cutoff)
	for _, table := range []string{"inputs", "terminal", "timeouts"} {
		a.exec("DELETE FROM "+table+" WHERE job IN (SELECT id FROM jobs WHERE ended<=?)", cutoff)
	}
	a.exec("DELETE FROM jobs WHERE ended<?", now()-30*86400)
}

// deliver sends result e-mails. It sleeps until the worker pokes it, until the
// next retry is due, or for at most a minute (a lost poke is then still found).
func (a *App) deliver() {
	var cleaned time.Time
	for {
		var wake <-chan struct{}
		if a.deliverWake != nil {
			wake = a.deliverWake.C()
		}
		if time.Since(cleaned) >= cleanupEvery {
			a.cleanup()
			cleaned = time.Now()
		}
		if a.deliverOne() {
			time.Sleep(time.Second) // stay well under the provider's rate limit
			continue
		}
		wait := time.Minute
		if until := a.sendBlock.Load(); until > now() {
			wait = min(wait, time.Duration(until-now()+1)*time.Second)
		}
		if next, ok := a.one("SELECT min(retry) AS t FROM jobs WHERE delivery='pending' AND retry>?", now())["t"].(int64); ok {
			wait = min(wait, time.Duration(next-now()+1)*time.Second)
		}
		select {
		case <-wake:
		case <-time.After(wait):
		}
	}
}

// deliverOne sends the next due result and reports whether there was one.
func (a *App) deliverOne() bool {
	if now() < a.sendBlock.Load() {
		return false
	}
	j := a.one("SELECT jobs.* FROM jobs JOIN users USING(email) WHERE delivery='pending' AND retry<=? AND users.state='approved' AND ended>? ORDER BY id LIMIT 1", now(), now()-retentionSeconds)
	if j == nil {
		return false
	}
	a.deliverJob(j)
	return true
}
func mailRank(f File) int {
	if strings.EqualFold(path.Ext(f.Name), ".pdf") {
		return 0
	}
	return 1
}
func (a *App) deliverJob(j map[string]any) {
	id := j["id"].(int64)
	var files []File
	attached := 0
	text := fmt.Sprintf("Orbiter job #%d · %s\n%s\n%s\n\n%s/?job=%d", id, j["state"], j["title"], j["note"], a.origin, id)
	// Preserve Orbiter-specific formats in the dashboard without letting a
	// restricted email attachment prevent the delivery of the entire result.
	results := decode(j["files"])
	// PDFs first, so that they are the last to be left out for their size.
	slices.SortStableFunc(results, func(x, y File) int { return mailRank(x) - mailRank(y) })
	for _, f := range results {
		switch strings.ToLower(path.Ext(f.Name)) {
		case ".tex", ".csv", ".pdf", ".txt", ".png", ".jpg", ".jpeg", ".bmp":
			// E-mail providers cap the message size: larger results stay in the portal.
			if attached+len(f.Data) > mailBytes {
				text += "\nDownload in Jobs (too large to attach): " + f.Name
				continue
			}
			attached += len(f.Data)
			files = append(files, f)
		default:
			text += "\nDownload in Jobs: " + f.Name
		}
	}
	if start, ok := j["started"].(int64); ok {
		text += fmt.Sprintf("\nRuntime: %d s", j["ended"].(int64)-start)
	}
	if j["command"] != "" && (j["state"] == "succeeded" || j["state"] == "partial" || j["state"] == "failed" || j["state"] == "timed_out") {
		text += "\n\nTo continue, reply to this e-mail with a new command block between BEGIN ORBITER and END ORBITER lines. The files of this job stay available as inputs for 7 days."
	}
	summary := text
	text, files = a.terminalMail(j, text, files)
	key := hash(fmt.Sprint(a.inbox, id, j["created"], j["email"]))
	subject, headers := fmt.Sprintf("[Orbiter #%d] %s", id, j["state"]), map[string]string(nil)
	// Answer inside the sender's conversation: same subject, and headers that
	// make mail clients put the result under their message.
	if refs, _ := j["refs"].(string); refs != "" {
		subj, _ := j["subj"].(string)
		if subj == "" {
			subj = "Orbiter computation"
		}
		ids := strings.Fields(refs)
		subject, headers = "Re: "+subj, map[string]string{"In-Reply-To": ids[len(ids)-1], "References": refs}
	}
	cc := strings.Fields(fmt.Sprint(j["cc"]))
	if j["cc"] == nil {
		cc = nil
	}
	err := a.send(j["email"].(string), cc, subject, text, files, key, headers)
	// Retry without attachments only after an explicit payload rejection.
	if len(files) > 0 && (err == resendStatus(413) || err == resendStatus(422)) {
		err = a.send(j["email"].(string), cc, subject, summary+"\nThe email provider rejected the attachments. Sign in using the link above to download the full terminal output and results within 7 days.", nil, key+"-link", headers)
	}
	var limit limitError
	if errors.As(err, &limit) {
		// Not a failure of this message: keep it, do not use up a retry, and
		// stop trying other messages until the limit has passed.
		until := limit.until()
		a.exec("UPDATE jobs SET retry=? WHERE id=?", until, id)
		a.sendBlock.Store(until)
		log.Printf("Delivery #%d postponed until %s (%s)", id, time.Unix(until, 0).UTC().Format(time.RFC3339), limit.name)
		return
	}
	if err == nil {
		status := "sent"
		if a.local {
			status = "preview"
		}
		a.exec("UPDATE jobs SET delivery=? WHERE id=?", status, id)
		return
	}
	log.Printf("Delivery #%d: %v", id, err)
	attempt := j["attempts"].(int64)
	if attempt >= 3 {
		a.exec("UPDATE jobs SET delivery='failed' WHERE id=?", id)
		return
	}
	a.exec("UPDATE jobs SET attempts=attempts+1, retry=? WHERE id=?", now()+[]int64{60, 300, 1800}[attempt], id)
}

var (
	htmlDrop = regexp.MustCompile(`(?is)<(head|style|script)\b[^>]*>.*?</(head|style|script)>`)
	// Block tags end a line, and so does <br>. The raw line break after a tag
	// is swallowed so that "<br>\n" is one line break, not two.
	htmlBreak = regexp.MustCompile(`(?i)(<br\s*/?>|</?(p|div|pre|li|tr|h[1-6]|blockquote)\b[^>]*>)\n?`)
	htmlTag   = regexp.MustCompile(`(?s)<[^>]*>`)
)

// bodyText is the plain text of a message. Some mail systems send only HTML
// (or an empty text part), so then the text is rebuilt from the HTML.
func bodyText(m Mail) string {
	if strings.TrimSpace(m.Text) != "" || strings.TrimSpace(m.HTML) == "" {
		return m.Text
	}
	s := htmlDrop.ReplaceAllString(m.HTML, "")
	s = htmlBreak.ReplaceAllString(s, "\n")
	return html.UnescapeString(htmlTag.ReplaceAllString(s, ""))
}

// cleanBody undoes what mail clients do to text: Windows line ends, no-break
// spaces, typographic quotes and spaces at the end of a line (which would hide
// a BEGIN ORBITER marker or break a trailing backslash).
func cleanBody(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u00a0", " ", "\u200b", "", "\ufeff", "",
		"\u201c", "\"", "\u201d", "\"", "\u2018", "'", "\u2019", "'").Replace(s)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.Join(lines, "\n")
}
