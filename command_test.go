package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

const graphCmd = "-v 2 -define G -graph -Hamming 3 2 -end -with G -do -graph_theoretic_activity "
const inputCmd = `orbiter.out -v 2 -csv_file_select_cols "data file.csv" "_selected" B`
const exampleData = "Row,A,B\n0,1,2\n1,2,3\nEND\n"

func TestArguments(t *testing.T) {
	for text, want := range map[string][]string{
		"orbiter.out -v 8 -define F -finite_field -q 37 -end":       {"-v", "8", "-define", "F", "-finite_field", "-q", "37", "-end"},
		"$(ORBITER) -matrix \\\r\n \"1  2  3\" '' 'a b'":            {"-matrix", "1  2  3", "", "a b"},
		`./orbiter -text "a \"quote\" and \alpha" 'a\b' file\ name`: {"-text", `a "quote" and \alpha`, `a\b`, "file name"},
		"-future_option $HOME * | ;":                                {"-future_option", "$HOME", "*", "|", ";"},
	} {
		got, err := orbiterArgs(text)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q %v, want %q", text, got, err, want)
		}
	}
}
func TestArbitraryOrbiterCommands(t *testing.T) {
	if os.Getenv("DOCKER_TEST") != "1" {
		t.Skip("requires Docker")
	}
	examples := []struct {
		name, cmd string
		want      []string
	}{
		{"set", `-v 2 -define S -set -here "2,3,5,7,11,13" -end -print_symbols`, nil},
		{"graph", graphCmd + "-export_csv -end -with G -do -graph_theoretic_activity -export_graphviz -end -with G -do -graph_theoretic_activity -save -end", []string{"Hamming_3_2.csv", "Hamming_3_2.gv", "Hamming_3_2.colored_graph"}},
		{"automorphism", graphCmd + "-automorphism_group -end", []string{"Hamming_3_2_report.tex", "Hamming_3_2_report.pdf", "Hamming_3_2_gens.csv"}},
		{"two-reports", "-v 2 -define X -finite_field -q 37 -end -with X -do -finite_field_activity -cheat_sheet_GF -end\n-define Y -finite_field -q 3 -end -with Y -do -finite_field_activity -cheat_sheet_GF -end", []string{"GF_37.tex", "GF_37.pdf", "GF_3.tex", "GF_3.pdf"}},
	}
	for _, ex := range examples {
		t.Run(ex.name, func(t *testing.T) {
			r := compute(context.Background(), "orbiter-test-"+token(4), ex.cmd)
			if r.State != "succeeded" || !strings.Contains(r.Output, "The Orbiter session is finished.") {
				t.Fatalf("%s %s %v", r.State, r.Note, inputNames(r.Files))
			}
			for _, file := range ex.want {
				if !slices.Contains(inputNames(r.Files), file) {
					t.Errorf("missing %s in %v", file, inputNames(r.Files))
				}
			}
		})
	}
	r := compute(context.Background(), "orbiter-test-"+token(4), "-not_a_command")
	if r.State != "failed" || !strings.Contains(r.Output, "unrecognized") {
		t.Error("expected diagnostic from Orbiter")
	}
}

type mockCDN struct{ http.RoundTripper }

func (m mockCDN) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "cdn.resend.app" {
		if r.Header.Get("Authorization") != "" {
			return nil, fmt.Errorf("leaked API authorization")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(exampleData)), Header: make(http.Header)}, nil
	}
	return m.RoundTripper.RoundTrip(r)
}

func TestInputAttachment(t *testing.T) {
	a := fixture(t)
	original := http.DefaultTransport
	http.DefaultTransport = mockCDN{original}
	defer func() { http.DefaultTransport = original }()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/emails/receiving/abc/attachments" {
			t.Error("unexpected endpoint")
		}
		fmt.Fprintf(w, `{"has_more":false,"data":[{"id":"csv","filename":"data file.csv","size":%d,"download_url":"https://cdn.resend.app/example"}]}`, len(exampleData))
	}))
	defer mock.Close()
	a.api = mock.URL
	a.exec("INSERT INTO users(email,state,created) VALUES(?,'approved',?)", user, now())
	msg := Mail{ID: "abc", From: user, To: []string{a.inbox}, Subject: "[Orbiter] Project", Text: "BEGIN ORBITER\r\n" + inputCmd + "\r\nEND ORBITER", Attachments: []json.RawMessage{json.RawMessage(`{"id":"csv"}`)}}
	if err := a.ingest(msg); err != nil {
		t.Fatal(err)
	}
	if a.one("SELECT command FROM jobs WHERE state='queued'")["command"] != inputCmd {
		t.Fatal("input command changed")
	}
	if os.Getenv("DOCKER_TEST") == "1" {
		if !a.runOne() {
			t.Fatal("no job")
		}
		row := a.one("SELECT * FROM jobs WHERE id=1")
		files := decode(row["files"])
		if row["state"] != "succeeded" || len(files) != 1 || files[0].Name != "data file_selected.csv" || !strings.Contains(string(files[0].Data), `1,"3"`) {
			t.Fatalf("%v %s %s", inputNames(files), row["state"], row["note"])
		}
	} else {
		a.exec("UPDATE jobs SET state='succeeded',ended=? WHERE id=1", now())
	}
	if msg := a.enqueue(user, "Again", inputCmd, 1, "", ""); msg != "" {
		t.Fatal(msg)
	}
	files := a.jobInputs(2)
	if len(files) != 1 || string(files[0].Data) != exampleData {
		t.Fatal("input lost on rerun")
	}
	a.exec("UPDATE jobs SET ended=? WHERE id=1", now()-retentionSeconds-1)
	a.cleanup()
	if len(a.jobInputs(1)) != 0 || len(a.jobInputs(2)) != 1 {
		t.Fatal("incorrect input retention")
	}
}
func TestInputBoundaries(t *testing.T) {
	for _, name := range []string{"../a", "/etc/hosts", "a/b", "dir\\file", ".hidden", "a\r\nb", ""} {
		if _, err := inputArchive([]File{{name, nil}}); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, url := range []string{"http://cdn.resend.app/", "https://example.org/", "https://cdn.resend.app.example.org/"} {
		if _, err := downloadInputs([]attachment{{Name: "test.csv", URL: url}}); err != errInput {
			t.Error("unexpected download target")
		}
	}
}
