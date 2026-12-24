package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBucketFiles(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/environments/env_1/buckets", map[string]any{"buckets": []any{map[string]any{"bkt": "bkt_1", "name": "uploads"}}})
	var put, putType string
	full := false
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_, _ = io.WriteString(w, "meow")
			return
		}
		if full {
			w.WriteHeader(403)
			_, _ = io.WriteString(w, "<Error><Code>QuotaExceeded</Code></Error>")
			return
		}
		b, _ := io.ReadAll(r.Body)
		put, putType = string(b), r.Header.Get("Content-Type")
		if r.ContentLength != int64(len(b)) {
			t.Errorf("Content-Length %d for %d bytes", r.ContentLength, len(b))
		}
	}))
	defer store.Close()
	const ob = "/v1/cloud/buckets/bkt_1/objects"
	f.on("GET "+ob, map[string]any{"objects": []any{}})
	f.on("POST "+ob+"/upload", map[string]any{"key": "photos/cat.png", "url": store.URL + "/up", "method": "PUT"})
	f.on("POST "+ob+"/download", map[string]any{"key": "photos/", "name": "../photos.zip", "url": store.URL + "/down"})
	dir := t.TempDir()
	src := filepath.Join(dir, "cat.png")
	_ = os.WriteFile(src, []byte("purr"), 0o600)

	if code, _, e := f.dcloud(t, "bucket", "files", "uploads", "photos", "--search", "c a"); code != 0 || !strings.Contains(e, "starts with") {
		t.Fatalf("files: %d %s", code, e)
	}
	if c := f.called("GET " + ob); len(c) != 1 || !strings.Contains(c[0], "prefix=photos%2F") || !strings.Contains(c[0], "search=c+a") {
		t.Fatalf("files asked %v", c)
	}
	if code, _, e := f.dcloud(t, "bucket", "upload", "uploads", src, "photos/"); code != 0 || put != "purr" || putType != "image/png" {
		t.Fatalf("upload: %d %s; the store got %q %q", code, e, put, putType)
	}
	if b := f.body(t, "POST "+ob+"/upload", 0); b["key"] != "photos/cat.png" || b["size"] != 4.0 || b["overwrite"] != false {
		t.Fatalf("upload asked %v", b)
	}
	empty := filepath.Join(dir, "empty")
	_ = os.WriteFile(empty, nil, 0o600)
	if code, _, e := f.dcloud(t, "bucket", "upload", "uploads", empty); code != 0 || put != "" {
		t.Fatalf("an empty file: %d %s", code, e)
	}
	full = true
	if code, _, e := f.dcloud(t, "bucket", "upload", "uploads", src); code == 0 || !strings.Contains(e, "limit") {
		t.Fatalf("a full bucket: %d %s", code, e)
	}
	if code, _, e := f.dcloud(t, "bucket", "upload", "uploads", dir); code == 0 || !strings.Contains(e, "one file at a time") {
		t.Fatalf("a folder: %d %s", code, e)
	}
	f.on("POST "+ob+"/upload", func(*http.Request) (int, any) {
		return 409, apiErr{"BUCKET_OBJECT_EXISTS", "taken"}
	})
	if code, _, e := f.dcloud(t, "bucket", "upload", "uploads", src); code == 0 || !strings.Contains(e, "--overwrite") {
		t.Fatalf("a taken name: %d %s", code, e)
	}

	// a folder's .zip lands in the folder named, under its last name only, and replaces nothing unasked
	if code, _, e := f.dcloud(t, "bucket", "download", "uploads", "photos/", dir); code != 0 {
		t.Fatalf("download: %d %s", code, e)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "photos.zip")); string(got) != "meow" {
		t.Fatalf("saved %q", got)
	}
	if code, _, e := f.dcloud(t, "bucket", "download", "uploads", "photos/", dir); code == 0 || !strings.Contains(e, "--overwrite") {
		t.Fatalf("a file that is there: %d %s", code, e)
	}
	if code, _, e := f.dcloud(t, "bucket", "download", "uploads", "photos/", dir, "--overwrite"); code != 0 {
		t.Fatalf("overwrite: %d %s", code, e)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".dcloud-*")); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}

	// a folder is deleted a few seconds' worth at a time
	n := 0
	f.on("GET "+ob+"/info", map[string]any{"key": "photos/", "folder": true, "files": 30, "size": 2048, "complete": true})
	f.on("DELETE "+ob, func(*http.Request) (int, any) { n++; return 200, map[string]any{"files": 15, "done": n == 2} })
	if code, o, e := f.dcloud(t, "bucket", "rm", "uploads", "photos/"); code == 0 || n != 0 {
		t.Fatalf("rm without --yes: %d %s %s", code, o, e)
	}
	if code, o, e := f.dcloud(t, "--yes", "bucket", "rm", "uploads", "photos/"); code != 0 || n != 2 || !strings.Contains(o+e, "30 files") {
		t.Fatalf("rm: %d %d %s %s", code, n, o, e)
	}
}
