package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const inputLimit = 4 << 20

// Files handed to pdfLaTeX. They take memory of its container.
const texInputLimit = 32 << 20

// E-mail may carry 8 attachments; a portal session may hold 50 files.
const maxInputFiles = 50

var errInput = errors.New("Use up to 8 uniquely named data files (4 MiB total), without paths or hidden files.")

// Only flat, portable names may cross the job boundary. Never unpack an email archive.
func safeName(name string) bool {
	return len(name) > 0 && len(name) <= 200 && utf8.ValidString(name) &&
		name[0] != '.' && path.Base(name) == name && strings.TrimSpace(name) == name &&
		!strings.ContainsAny(name, "\\/:\"") && strings.IndexFunc(name, unicode.IsControl) < 0
}

type attachment struct {
	ID   string `json:"id"`
	Name string `json:"filename"`
	URL  string `json:"download_url"`
	Size int64  `json:"size"`
}

func (a *App) inputs(m Mail) ([]File, error) {
	if len(m.Attachments) == 0 {
		return nil, nil
	}
	if len(m.Attachments) > 8 || !emailID.MatchString(m.ID) {
		return nil, errInput
	}
	var list struct {
		Data []attachment
		More bool `json:"has_more"`
	}
	if err := a.resend("GET", "/emails/receiving/"+m.ID+"/attachments", nil, "", &list); err != nil {
		return nil, err
	}
	if list.More || len(list.Data) != len(m.Attachments) {
		return nil, errInput
	}
	return downloadInputs(list.Data)
}

func downloadInputs(items []attachment) ([]File, error) {
	// Only signed download links returned by the authenticated Resend API.
	// Use a separate client without the API key and never follow redirects.
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var files []File
	seen := map[string]bool{}
	remaining := int64(inputLimit)
	for _, item := range items {
		lower := strings.ToLower(item.Name)
		if !safeName(item.Name) || seen[lower] || item.Size < 0 || item.Size > remaining {
			return nil, errInput
		}
		seen[lower] = true
		u, e := url.Parse(item.URL)
		if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !(u.Hostname() == "cdn.resend.app" || strings.HasSuffix(u.Hostname(), ".resend.com")) {
			return nil, errInput
		}
		req, e := http.NewRequestWithContext(ctx, "GET", item.URL, nil)
		if e != nil {
			return nil, errInput
		}
		resp, e := client.Do(req)
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(io.LimitReader(resp.Body, remaining+1))
		resp.Body.Close()
		if e != nil || resp.StatusCode != 200 || int64(len(b)) != item.Size {
			return nil, errors.New("attachment retrieval failed")
		}
		files = append(files, File{item.Name, b})
		remaining -= int64(len(b))
	}
	return files, nil
}

func inputArchive(files []File) ([]byte, error) { return archive(files, inputLimit) }

// The archive is generated here from validated files, never supplied by a user.
func archive(files []File, limit int) ([]byte, error) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	size := 0
	for _, file := range files {
		size += len(file.Data)
		if size > limit || len(files) > maxInputFiles || !safeName(file.Name) {
			return nil, errInput
		}
		if e := tw.WriteHeader(&tar.Header{Name: file.Name, Mode: 0600, Size: int64(len(file.Data)), Typeflag: tar.TypeReg}); e != nil {
			return nil, e
		}
		if _, e := tw.Write(file.Data); e != nil {
			return nil, e
		}
	}
	if e := tw.Close(); e != nil {
		return nil, e
	}
	return b.Bytes(), nil
}

func inputNames(files []File) []string {
	names := []string{}
	for _, f := range files {
		names = append(names, f.Name)
	}
	return names
}

func (a *App) jobInputs(id int64) []File {
	return decode(a.one("SELECT data FROM inputs WHERE job=?", id)["data"])
}
func encodeInputs(files []File) []byte {
	b, err := json.Marshal(files)
	check(err)
	return b
}
