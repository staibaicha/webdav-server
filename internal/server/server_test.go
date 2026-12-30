package server

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

// TestDAV 验证常用操作和外部文件隔离。
func TestDAV(t *testing.T) {
	dir := t.TempDir()
	root, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	c := config.Config{Username: "test", Password: rand.Text() + "aB3"}
	s := newService(c, root, nil)
	// 执行一次带可选认证的协议请求。
	request := func(method, path, password string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader("payload"))
		if method != "PUT" {
			r.Body = http.NoBody
			r.ContentLength = 0
		}
		if password != "" {
			r.SetBasicAuth(c.Username, password)
		}
		if method == "PROPFIND" {
			r.Header.Set("Depth", "1")
		}
		r.Header.Set("Destination", "http://example.com/d/b")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for _, p := range []string{"", "wrong"} {
		if request("GET", "/", p).Code != 401 {
			t.Fatal("认证未生效")
		}
	}
	for _, step := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"OPTIONS", "/", 200, ""}, {"MKCOL", "/d/", 201, ""}, {"PUT", "/d/a", 201, ""}, {"PROPFIND", "/d/", 207, "/d/a"}, {"GET", "/d/a", 200, "payload"}, {"MOVE", "/d/a", 201, ""}, {"GET", "/d/b", 200, "payload"}, {"DELETE", "/d/b", 204, ""}, {"GET", "/d/b", 404, ""}, {"DELETE", "/d/", 204, ""},
	} {
		w := request(step.method, step.path, c.Password)
		if w.Code != step.status || !strings.Contains(w.Body.String(), step.body) {
			t.Fatalf("%v got %d %s", step, w.Code, w.Body.String())
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(outside+"/file", []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir+"/link"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/link/file", "/%2e%2e" + outside + "/file"} {
		for _, method := range []string{"GET", "PUT", "DELETE"} {
			if request(method, path, c.Password).Code < 400 {
				t.Fatal(method, path)
			}
		}
	}
	if b, err := os.ReadFile(outside + "/file"); err != nil || string(b) != "safe" {
		t.Fatal("外部文件被修改")
	}
}
