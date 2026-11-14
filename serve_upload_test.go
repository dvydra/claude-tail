package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func upload(t *testing.T, url string, body []byte) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, bytes.NewReader(body))
	req.Header.Set(serveSecretHdr, testSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestServeUploadSavesUnderSession(t *testing.T) {
	s, ts := testServer(t, "/x/"+testSID+".jsonl")
	base := ts.URL + "/v1/sessions/" + testSID + "/upload?name="

	code, body := upload(t, base+"shot.jpg", []byte("JPEGDATA"))
	if code != 200 {
		t.Fatalf("upload: %d %s", code, body)
	}
	var got struct{ Path string }
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(serveDir(s.home), "uploads", testSID)
	if filepath.Dir(got.Path) != dir || !strings.HasSuffix(got.Path, "shot.jpg") {
		t.Errorf("path = %s, want under %s ending shot.jpg", got.Path, dir)
	}
	if b, _ := os.ReadFile(got.Path); string(b) != "JPEGDATA" {
		t.Errorf("content = %q", b)
	}
	if fi, _ := os.Stat(got.Path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}

	// Same name again gets its own file, not an overwrite.
	_, body2 := upload(t, base+"shot.jpg", []byte("SECOND"))
	var got2 struct{ Path string }
	json.Unmarshal([]byte(body2), &got2)
	if got2.Path == got.Path || got2.Path == "" {
		t.Errorf("second upload path = %q (first %q)", got2.Path, got.Path)
	}
}

func TestServeUploadNameCannotEscape(t *testing.T) {
	s, ts := testServer(t, "/x/"+testSID+".jsonl")
	code, body := upload(t, ts.URL+"/v1/sessions/"+testSID+"/upload?name=..%2F..%2Fevil%20name%24.sh", []byte("x"))
	if code != 200 {
		t.Fatalf("upload: %d %s", code, body)
	}
	var got struct{ Path string }
	json.Unmarshal([]byte(body), &got)
	dir := filepath.Join(serveDir(s.home), "uploads", testSID)
	if filepath.Dir(got.Path) != dir {
		t.Errorf("escaped: %s", got.Path)
	}
	if strings.ContainsAny(filepath.Base(got.Path), " $/") {
		t.Errorf("name not cleaned: %s", filepath.Base(got.Path))
	}
}

func TestServeUploadRefusals(t *testing.T) {
	_, ts := testServer(t, "/x/"+testSID+".jsonl")
	if code, _ := upload(t, ts.URL+"/v1/sessions/bbbbbbbb-0000-0000-0000-000000000001/upload?name=a", []byte("x")); code != 404 {
		t.Errorf("unknown session: %d", code)
	}
	if code, _ := upload(t, ts.URL+"/v1/sessions/"+testSID+"/upload?name=a", nil); code != 400 {
		t.Errorf("empty body: %d", code)
	}
	old := serveMaxUpload
	serveMaxUpload = 8
	t.Cleanup(func() { serveMaxUpload = old })
	if code, _ := upload(t, ts.URL+"/v1/sessions/"+testSID+"/upload?name=a", []byte("123456789")); code != 413 {
		t.Errorf("too big: %d", code)
	}
}

func TestUploadName(t *testing.T) {
	for in, want := range map[string]string{
		"shot.jpg":          "shot.jpg",
		"../../etc/passwd":  "passwd",
		"my photo (1).HEIC": "my_photo__1_.HEIC",
		"":                  "file",
		"..":                "file",
		".hidden":           "hidden",
	} {
		if got := uploadName(in); got != want {
			t.Errorf("uploadName(%q) = %q, want %q", in, got, want)
		}
	}
}
