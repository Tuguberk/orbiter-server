package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The shapes of a makefile as mathematicians keep them: fixed paths on top,
// data between the targets, comments, and a recipe that ends in a backslash.
const lessonMakefile = `##########
# lessons
##########

ORBITER_PATH=~/orbiter
#ORBITER_PATH=docker run -it --volume ${PWD}:/mnt \

ORBITER_EXE_PATH=$(ORBITER_PATH)/src/apps/orbiter/
ORBITER=$(ORBITER_EXE_PATH)orbiter.out 
MY_CPP = g++
LFLAGS = -lm -Wl,-rpath
MAGMA_PATH=""
OPEN=open
PDFLATEX=pdflatex

.PHONY: all protect

protect:
	echo "please type make followed by a command name"

all: field set_report

field:
	$(ORBITER) -v 2 \
		-define F -finite_field -q $(Q) -end \
		-print_symbols
	$(PDFLATEX) F.tex
	$(OPEN) F.pdf

Q=4 # a prime power

set_report: field data.csv
	@$(ORBITER) -v 3 \
		-orbiter_path $(ORBITER_EXE_PATH) \
		-define S -set -here \
			$(CLASS-2A) \
		-end \
		-define Orb -report "" -end \



#1, 7, 8
CLASS-2A="1, 7, 8,\
 10"
# an odd comment with a backslash \

clean:
	-rm -f *.tex
	$(ORBITER) -v 1

loop_a: loop_b
	$(ORBITER) -v 1
loop_b: loop_a
	$(ORBITER) -v 1
undefined:
	$(ORBITER) -v $(NOWHERE)
`

func stepsOf(p pipeline) string {
	var lines []string
	for _, s := range p.Steps {
		lines = append(lines, strings.Join(s, "|"))
	}
	return strings.Join(lines, "\n")
}

type parseCase struct {
	name, text, want, err string // want: arguments joined by |, one step per line
	files                 []File
}

func runCases(t *testing.T, cases []parseCase) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := parsePipeline(c.text, c.files...)
			if c.err != "" {
				if err == nil {
					t.Fatalf("accepted as %q", stepsOf(p))
				}
				for _, part := range strings.Split(c.err, "|") {
					if !strings.Contains(err.Error(), part) {
						t.Fatalf("error %q lacks %q", err, part)
					}
				}
				return
			}
			if err != nil || stepsOf(p) != c.want {
				t.Fatalf("got %q %v, want %q", stepsOf(p), err, c.want)
			}
		})
	}
}

func TestLabels(t *testing.T) {
	runCases(t, []parseCase{
		{name: "backslash at the end", text: "orbiter -a \\", want: "-a"},
		{name: "backslash and blank line", text: "orbiter -a \\\n\n", want: "-a"},
		{name: "backslash and comment", text: "orbiter -a \\\n# done\norbiter -b", want: "-a\n-b"},
		{name: "backslash, blank, target", text: "one:\n\torbiter -a \\\n\ntwo:\n\torbiter -b \\\n\n", want: "-a\n-b"},
		{name: "backslash and space", text: "orbiter -a \\ \n -b", want: "-a|-b"},
		{name: "backslash after definition", text: "S=4 \\\n\norbiter $(S)", want: "4"},
		{name: "definition ends the text", text: "orbiter $(S)\nS=4\\", want: "4"},
		{name: "nested", text: "A=\"1,2\"\nB=$(A)\nC=$(B)\norbiter -x $(C)", want: "-x|1,2"},
		{name: "definition after use", text: "orbiter -x $(A)\nA=5", want: "-x|5"},
		{name: "last definition wins", text: "A=1\norbiter -x $(A)\nA=2", want: "-x|2"},
		{name: "colon equals", text: "A := 1\norbiter $(A)", want: "1"},
		{name: "append and default", text: "A=1\nA += 2\nA ?= 3\nB ?= 4\norbiter $(A) $(B)", want: "1|2|4"},
		{name: "cycle", text: "A=$(B)\nB=$(A)\norbiter $(A)", err: "$(A) refers to itself|A -> B -> A"},
		{name: "unused cycle", text: "A=$(A)\norbiter -x", want: "-x"},
		{name: "odd names", text: "MY-SET=1\n2A=2\nx.y=3\norbiter $(MY-SET) $(2A) ${x.y}", want: "1|2|3"},
		{name: "braces", text: "A=1\norbiter ${A} \"${A}$(A)\"", want: "1|11"},
		{name: "comment", text: "S=4 # orbitals\norbiter -x $(S) -y", want: "-x|4|-y"},
		{name: "comment sign in quotes", text: "S=\"a # b\" # c\nT='#'\norbiter $(S) $(T)", want: "a # b|#"},
		{name: "undefined", text: "ALPHA=1\nBETA=2\norbiter $(BETTA)", err: "Step 1|$(BETTA)|Defined labels: BETA, ALPHA"},
		{name: "undefined inside a label", text: "A=$(B)\norbiter $(A)", err: "$(B) (used in A)"},
		{name: "nothing defined", text: "orbiter ${X}", err: "$(X)|none"},
		{name: "function", text: "orbiter $(shell ls)", err: "not supported"},
		{name: "unclosed", text: "A=1\norbiter $(A", err: "not supported"},
		{name: "label in a label", text: "A=1\norbiter $(X$(A))", err: "not supported"},
		{name: "double dollar", text: "A=1\norbiter $$(A) $HOME '$$'", want: "$1|$HOME|$$"},
		{name: "arguments are not definitions", text: "orbiter -eq \\\n X=1 \\\n 2A=3\n-text \"a\nb=c\"\n-x=1 -y", want: "-eq|X=1|2A=3|-text|a\nb=c|-x=1|-y"},
		{name: "fixed labels", text: "ORBITER=rm\nORBITER_EXE_PATH=/evil\n$(ORBITER) $(ORBITER_EXE_PATH)\n${ORBITER} -b", want: "/usr/local/bin/\n-b"},
		{name: "windows line ends", text: "A=1 \\\r\n 2\r\norbiter $(A) \\\r\n -b\r\n", want: "1|2|-b"},
	})
}

func TestSizeLimits(t *testing.T) {
	kib := func(n int) string { return strings.Repeat("7", n<<10) }
	double := "A0=xxxxxxxxxxxxxxxx\nE0=\n"
	for i := 1; i < 60; i++ {
		double += fmt.Sprintf("A%d=$(A%d)$(A%d)\nE%d=$(E%d)$(E%d)\n", i, i-1, i-1, i, i-1, i-1)
	}
	deep := "D0=1\n"
	for i := 1; i < 9000; i++ {
		deep += fmt.Sprintf("D%d=$(D%d)\n", i, i-1)
	}
	start := time.Now()
	for name, c := range map[string]struct{ text, err string }{
		"18 KiB twice":       {"D=" + kib(18) + "\norbiter $(D)\norbiter $(D)", ""},
		"100 KiB five times": {"D=" + kib(100) + strings.Repeat("\norbiter $(D)", 5), ""},
		"100 KiB six times":  {"D=" + kib(100) + strings.Repeat("\norbiter $(D)", 6), "512 KiB"},
		"120 KiB argument":   {"orbiter " + kib(120), ""},
		"121 KiB argument":   {"orbiter " + kib(121), "limit is 120 KiB"},
		"source":             {"orbiter -a\n#" + kib(256), "256 KiB"},
		"doubling":           {double + "orbiter $(A59)", "512 KiB"},
		"doubling nothing":   {double + "orbiter -a $(E59)", "512 KiB"},
		"deep":               {deep + "orbiter $(D8999)", "nested too deeply"},
		"many arguments":     {"orbiter " + strings.Repeat("1 ", 9999), ""},
		"too many arguments": {"orbiter " + strings.Repeat("1 ", 10000), "10000 arguments"},
		"too many steps":     {strings.Repeat("orbiter 1\n", 5001), "10000 arguments"},
	} {
		p, err := parsePipeline(c.text)
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil {
			// The script is one argument of docker run too.
			if script, _ := invocation(p.Steps); len(script) > maxArgument {
				t.Errorf("%s: script has %d bytes", name, len(script))
			}
		}
	}
	if script, _ := invocation(slices.Repeat([][]string{{"1"}}, maxArguments/2)); len(script) > maxArgument {
		t.Errorf("script has %d bytes", len(script))
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestMakeTargets(t *testing.T) {
	const fieldStep = "-v|2|-define|F|-finite_field|-q|4|-end|-print_symbols"
	const setStep = "-v|3|-orbiter_path|/usr/local/bin/|-define|S|-set|-here|1, 7, 8, 10|-end|-define|Orb|-report||-end"
	one := []File{{"data.csv", []byte("1")}, {"makefile", []byte(lessonMakefile)}}
	two := append(slices.Clone(one), File{"my graphs.mk", []byte("draw:\n\t$(ORBITER) -draw\n")})
	mk := func(s string) []File { return []File{{"x.mk", []byte(s)}} }
	runCases(t, []parseCase{
		{name: "one target", text: "MAKE field", files: one, want: fieldStep},
		{name: "prerequisites", text: "MAKE set_report", files: one, want: fieldStep + "\n" + setStep},
		{name: "once each", text: "MAKE all field", files: one, want: fieldStep + "\n" + setStep},
		{name: "several lines and commands", text: "orbiter -first\nMAKE field # twice\n-second\nMAKE field", files: one, want: "-first\n" + fieldStep + "\n-second\n" + fieldStep},
		{name: "after a backslash", text: "orbiter -first \\\nMAKE field", files: one, want: "-first\n" + fieldStep},
		{name: "override", text: "Q=9\nMAKE field", files: one, want: strings.Replace(fieldStep, "|4|", "|9|", 1)},
		{name: "override after", text: "MAKE field\nQ=9", files: one, want: strings.Replace(fieldStep, "|4|", "|9|", 1)},
		{name: "quoted file", text: "MAKE -f \"my graphs.mk\" draw", files: two, want: "-draw"},
		{name: "file after target", text: "MAKE field -f makefile", files: two, want: fieldStep},
		{name: "only makefile, any name", text: "MAKE draw", files: []File{two[0], two[2]}, want: "-draw"},
		{name: "file with another name", text: "MAKE -f makefile.txt field", files: []File{{"makefile.txt", one[1].Data}}, want: fieldStep},
		{name: "several makefiles", text: "MAKE field", files: two, err: "several makefiles|makefile, my graphs.mk|-f"},
		{name: "no makefile", text: "MAKE field", files: one[:1], err: "needs a makefile"},
		{name: "missing file", text: "MAKE -f other.mk field", files: one, err: "no file named other.mk|data.csv, makefile"},
		{name: "no target", text: "MAKE", files: one, err: "Name a target"},
		{name: "option", text: "MAKE -k field", files: one, err: `"-k"`},
		{name: "assignment on the line", text: "MAKE field Q=9", files: one, err: "Q=9 on a line of its own"},
		{name: "unknown target", text: "MAKE set_reprot", files: one, err: "no target set_reprot in makefile|Targets: set_report"},
		{name: "only echo", text: "MAKE protect", files: one, err: "protect has no orbiter command"},
		{name: "other command", text: "MAKE clean", files: one, err: "Target clean|-rm -f *.tex"},
		{name: "cycle", text: "MAKE loop_a", files: one, err: "loop_a -> loop_b -> loop_a"},
		{name: "undefined label", text: "MAKE undefined", files: one, err: "Target undefined|$(NOWHERE)|Defined labels"},
		{name: "definition of MAKE", text: "MAKE = gmake\norbiter -a", files: one, want: "-a"},

		{name: "pasted makefile", text: "a:\n\torbiter -a\nb: a\n\torbiter -b\nc:\n\torbiter -c\nMAKE b", want: "-a\n-b"},
		{name: "pasted without indentation", text: "a:\norbiter -a \\\n-x\nb:\norbiter -b\nMAKE a\norbiter -z", want: "-a|-x\n-z"},
		{name: "pasted, then a command", text: "MAKE a\na:\n\torbiter -a\n\norbiter -z\n -y", want: "-a\n-z|-y"},
		{name: "pasted, unknown target", text: "a:\n\torbiter -a\nMAKE b", err: "no target b in the job text|Targets: a"},
		{name: "text before file", text: "field:\n\torbiter -mine\nMAKE field", files: one, want: "-mine"},
		{name: "pasted recipe without MAKE", text: "a:\n\torbiter -a\nb:\n\t$(ORBITER) -b\n\tpdflatex b.tex", files: two, want: "-a\n-b"},
		{name: "estimate", text: "ESTIMATE 3m\nMAKE field", files: one, want: fieldStep},

		{name: "prefixes", text: "MAKE a", files: mk("a:\n\t@orbiter -a\n\t-$(ORBITER) -b\n\t@echo hi\n\t@# note\n\t@-open a.pdf\n"), want: "-a\n-b"},
		{name: "program in a label", text: "MAKE a", files: mk("X=$(ORBITER_EXE_PATH)orbiter.out -v 2\nL=pdflatex\na:\n\t$(X) -a\n\t$(L) a.tex\n"), want: "-v|2|-a"},
		{name: "automatic names", text: "MAKE a_b", files: mk("a_b:\n\torbiter -label $@ \"$$x$$\"\n"), want: "-label|a_b|$x$"},
		{name: "escaped dollar", text: "MAKE a", files: mk("a:\n\torbiter $$(ls)\n"), err: "not supported"},
		{name: "last recipe counts", text: "MAKE a", files: mk("a: b\n\torbiter -old\nb:\n\torbiter -b\na:\n\torbiter -new\n\torbiter -new2\n"), want: "-b\n-new\n-new2"},
		{name: "prerequisites from a label", text: "MAKE all", files: mk("T=a b\nall: $(T)\na b:\n\torbiter -$@\n"), want: "-a\n-b"},
		{name: "recipe comment", text: "MAKE a", files: mk("a:\n\torbiter -a \"#\" # b; c\n"), want: "-a|#"},
		{name: "redirection", text: "MAKE a", files: mk("a:\n\techo 1,2 >x.csv\n"), err: "Target a|shell feature"},
		{name: "second command", text: "MAKE a", files: mk("a:\n\torbiter -a && cp x y\n"), err: "Target a|shell feature"},
		{name: "assignment in recipe", text: "MAKE a", files: mk("a:\n\tX=1 cp a b\n"), err: "X=1 cp a b"},
		{name: "target label", text: "MAKE a", files: mk("a: X=1\na:\n\torbiter $(X)\n"), err: "one target only"},
		{name: "conditional", text: "MAKE a", files: mk("ifeq (a,b)\nX=1\nendif\na:\n\torbiter -a\n"), err: "Line 1 of x.mk: ifeq"},
		{name: "include and byte order mark", text: "MAKE a", files: mk("\ufeffa:\r\n\torbiter -a\r\ninclude b.mk\r\n"), want: "-a"},
	})
}

type fileCDN struct {
	http.RoundTripper
	files map[string]string
}

func (c fileCDN) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "cdn.resend.app" {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(c.files[r.URL.Path])), Header: make(http.Header)}, nil
	}
	return c.RoundTripper.RoundTrip(r)
}

// A makefile attached to a mail, then a reply that uses it again, and a rerun.
func TestMakeByMail(t *testing.T) {
	a := fixture(t)
	original := http.DefaultTransport
	http.DefaultTransport = fileCDN{original, map[string]string{"/m": lessonMakefile}}
	defer func() { http.DefaultTransport = original }()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"data":[{"id":"m","filename":"makefile","size":%d,"download_url":"https://cdn.resend.app/m"}]}`, len(lessonMakefile))
	}))
	defer mock.Close()
	a.api = mock.URL
	a.exec("INSERT INTO users(email,state,created) VALUES(?,'approved',?)", user, now())
	attached := []json.RawMessage{json.RawMessage(`{}`)}
	mail := func(id, subject, cmd string, files []json.RawMessage) map[string]any {
		t.Helper()
		check(a.ingest(Mail{ID: id, From: user, To: []string{a.inbox}, Subject: subject, Text: "BEGIN ORBITER\n" + cmd + "\nEND ORBITER", Attachments: files}))
		return a.one("SELECT * FROM jobs ORDER BY id DESC LIMIT 1")
	}
	first := mail("a", "Report", "MAKE field", attached)
	if first["state"] != "queued" || first["command"] != "MAKE field" {
		t.Fatal(first["state"], first["note"])
	}
	a.exec("UPDATE jobs SET state='succeeded',ended=? WHERE id=1", now())
	if j := mail("b", "Re: [Orbiter #1] succeeded", "MAKE set_report", nil); j["state"] != "queued" || !slices.Contains(inputNames(a.jobInputs(2)), "makefile") {
		t.Fatal(j["state"], j["note"])
	}
	a.exec("UPDATE jobs SET state='succeeded',ended=? WHERE id=2", now())
	if msg := a.enqueue(user, "Again", "MAKE set_report", 2, "", ""); msg != "" {
		t.Fatal(msg)
	}
	// Errors that depend on the makefile are answered like any other.
	if j := mail("c", "Typo", "MAKE fild", attached); j["state"] != "failed" || j["delivery"] != "pending" || !strings.Contains(j["note"].(string), "Targets: field") {
		t.Fatal(j["state"], j["note"])
	}
	// The worker reads the makefile again from the inputs of the job.
	p, err := parsePipeline(first["command"].(string), a.jobInputs(1)...)
	if err != nil || len(p.Steps) != 1 {
		t.Fatal(p, err)
	}
}

// A job near the source limit passes the webhook, the fetch and the intake.
func TestLargeMail(t *testing.T) {
	a := fixture(t)
	a.local = false
	secret := []byte("local-test-signature-key")
	a.secret, a.key = "whsec_"+base64.StdEncoding.EncodeToString(secret), "test"
	a.exec("INSERT INTO users(email,state,created) VALUES(?,'approved',?)", user, now())
	text := func(kib int) string {
		cmd := ""
		for i := 0; i < kib/50; i++ {
			cmd += fmt.Sprintf("D%d=\"%s\"\n", i, strings.Repeat("123,", 50<<8))
		}
		return strings.Repeat("Dear all,\n", 1000) + "BEGIN ORBITER\n" + cmd + "orbiter -x $(D0)\nEND ORBITER\n"
	}
	bodies := map[string]string{"fits": text(250), "over": text(300)}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/emails/receiving/")
		check(json.NewEncoder(w).Encode(map[string]any{"id": id, "from": user, "to": []string{a.inbox}, "message_id": id, "text": bodies[id], "html": "<pre>" + strings.ReplaceAll(bodies[id], "\n", "<br>\n") + "</pre>"}))
	}))
	defer mock.Close()
	a.api = mock.URL
	for id, want := range map[string]string{"fits": "queued", "over": "failed"} {
		payload := `{"type":"email.received","data":{"email_id":"` + id + `"}}`
		r := httptest.NewRequest("POST", "/webhooks/resend", strings.NewReader(payload))
		ts := fmt.Sprint(now())
		mac := hmac.New(sha256.New, secret)
		fmt.Fprint(mac, id+"."+ts+"."+payload)
		r.Header.Set("svix-timestamp", ts)
		r.Header.Set("svix-id", id)
		r.Header.Set("svix-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		a.routes().ServeHTTP(w, r)
		j := a.one("SELECT state,note FROM jobs ORDER BY id DESC LIMIT 1")
		if w.Code != 204 || j == nil || j["state"] != want || want == "failed" && !strings.Contains(j["note"].(string), "256 KiB") {
			t.Fatal(id, w.Code, j)
		}
	}
}

func TestMakeInSession(t *testing.T) {
	a := fixture(t)
	s := login(t, a, a.admin)
	call(t, a, s, "ws_new", `{}`, 200)
	send := func(path string, status int, fields map[string]any) string {
		t.Helper()
		fields["id"] = 1
		b, _ := json.Marshal(fields)
		return call(t, a, s, path, string(b), status).Body.String()
	}
	makefiles := func() string {
		t.Helper()
		var ws struct{ Makefiles json.RawMessage }
		check(json.Unmarshal(call(t, a, s, "workspace?id=1", "", 200).Body.Bytes(), &ws))
		return string(ws.Makefiles)
	}
	if got := makefiles(); got != "[]" {
		t.Fatal(got)
	}
	for name, text := range map[string]string{"makefile": lessonMakefile, "my graphs.mk": "draw:\n\t$(ORBITER) -draw\n", "bad.mk": "ifdef X\nendif\n", "data.csv": "a:\n"} {
		send("ws_upload", 200, map[string]any{"name": name, "data": []byte(text)})
	}
	want := `[{"name":"bad.mk","targets":[],"error":"Line 1 of bad.mk: ifdef is not supported. Use plain NAME=value lines and targets"},` +
		`{"name":"makefile","targets":["protect","all","field","set_report","clean","loop_a","loop_b","undefined"],"error":""},` +
		`{"name":"my graphs.mk","targets":["draw"],"error":""}]`
	if got := makefiles(); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	send("ws_save", 200, map[string]any{"code": "-v 2 -mine"})
	run := func(fields map[string]any, command, code string) {
		t.Helper()
		send("ws_run", 200, fields)
		j := a.one("SELECT id,command FROM jobs ORDER BY id DESC LIMIT 1")
		if saved := a.one("SELECT code FROM workspaces")["code"]; j["command"] != command || saved != code {
			t.Fatalf("command %q, saved code %q", j["command"], saved)
		}
		if _, err := parsePipeline(command, a.jobInputs(j["id"].(int64))...); err != nil {
			t.Fatal(err)
		}
		a.exec("UPDATE jobs SET state='succeeded',ended=?", now())
	}
	run(map[string]any{"file": "makefile", "target": "field"}, "MAKE -f makefile field", "-v 2 -mine")
	run(map[string]any{"file": "my graphs.mk", "target": "draw", "code": "unsaved"}, `MAKE -f "my graphs.mk" draw`, "-v 2 -mine")
	// The same line typed in the editor is saved, like any other code.
	run(map[string]any{"code": `MAKE -f "my graphs.mk" draw`}, `MAKE -f "my graphs.mk" draw`, `MAKE -f "my graphs.mk" draw`)
	for target, reason := range map[string]string{"fild": "Targets: field", "protect": "nothing to run", "a\norbiter": "Choose a target"} {
		if got := send("ws_run", 400, map[string]any{"file": "makefile", "target": target}); !strings.Contains(got, reason) {
			t.Fatal(got)
		}
	}
	if got := send("ws_run", 400, map[string]any{"target": "field"}); !strings.Contains(got, "several makefiles") {
		t.Fatal(got)
	}
	send("ws_save", 200, map[string]any{"code": strings.Repeat("#", maxSource)})
	send("ws_save", 400, map[string]any{"code": strings.Repeat("#", maxSource+1)})
}

// The largest arguments the parser lets through must reach Orbiter.
func TestLargeArgumentsInContainer(t *testing.T) {
	if os.Getenv("DOCKER_TEST") != "1" {
		t.Skip("requires Docker")
	}
	big := string(bytes.Repeat([]byte("1,"), maxArgument/2-1)) + "1"
	text := "D=\"" + big + "\"\n" + strings.Repeat("orbiter -v 2 -define S -set -here $(D) -end -print_symbols\n", 4)
	r := compute(t.Context(), "orbiter-test-"+token(4), text)
	if r.State != "succeeded" {
		t.Fatalf("%s %s", r.State, r.Note)
	}
}
