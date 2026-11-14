package main

// serve_upload.go takes a file from the phone (a photo, a screenshot, a PDF)
// and saves it on the Mac for the session's Claude to read. The app adds the
// returned path to the message it sends; Claude's Read tool handles images
// and PDFs from a path. Files go under serve/uploads/<session>/, never into a
// repo, so an upload can't show up in git status or vanish with a worktree.

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// serveMaxUpload caps one upload. A var so tests can lower it.
var serveMaxUpload int64 = 25 << 20

func uploadsDir(home, id string) string { return filepath.Join(serveDir(home), "uploads", id) }

// uploadName reduces a client-supplied name to a safe base name: the last
// path element, letters, digits, dot, dash and underscore only, no leading
// dot. It is only ever a name inside the session's uploads folder.
func uploadName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.TrimLeft(b.String(), ".")
	if len(out) > 100 {
		out = out[len(out)-100:]
	}
	if strings.Trim(out, "_") == "" {
		return "file"
	}
	return out
}

func (s *server) upload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validSessionID(id) {
		fail(w, httpError{http.StatusBadRequest, "bad session id"})
		return
	}
	if s.pathOf(id) == "" {
		fail(w, httpError{http.StatusNotFound, "no transcript for that session"})
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, serveMaxUpload))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		fail(w, httpError{http.StatusRequestEntityTooLarge, fmt.Sprintf("uploads are limited to %d MB", serveMaxUpload>>20)})
		return
	case err != nil:
		fail(w, httpError{http.StatusBadRequest, "could not read the upload"})
		return
	case len(data) == 0:
		fail(w, httpError{http.StatusBadRequest, "empty upload"})
		return
	}
	dir := uploadsDir(s.home, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fail(w, err)
		return
	}
	path, err := writeNewFile(dir, s.now().Format("20060102-150405-")+uploadName(r.URL.Query().Get("name")), data)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"path": path})
}

// writeNewFile writes data to dir/name, or dir/<stem>-2<ext> and so on when
// that exists. O_EXCL, so two uploads never share or overwrite a file.
func writeNewFile(dir, name string, data []byte) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		p := filepath.Join(dir, name)
		if i > 1 {
			p = filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			os.Remove(p)
			return "", err
		}
		return p, f.Close()
	}
	return "", errors.New("too many uploads with that name")
}
