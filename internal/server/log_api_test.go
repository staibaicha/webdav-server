package server

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

// TestLogAPI 验证 TLS 入口、独立身份认证、完整日志、日期及目录隔离。
func TestLogAPI(t *testing.T) {
	data := t.TempDir()
	fs, err := storage.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	c := config.Config{Username: "test", Password: rand.Text() + "aB3", Log: config.LogConfig{APIToken: rand.Text() + rand.Text(), RetentionDays: 7}}
	now := time.Now()
	today := now.Format(logDateLayout)
	yesterday := now.AddDate(0, 0, -1).Format(logDateLayout)
	old := now.AddDate(0, 0, -8).Format(logDateLayout)
	linkDate := now.AddDate(0, 0, -2).Format(logDateLayout)
	dirDate := now.AddDate(0, 0, -3).Format(logDateLayout)
	insideLinkDate := now.AddDate(0, 0, -4).Format(logDateLayout)
	payload := bytes.Repeat([]byte("2026 log line 日志\n"), 20000)
	for name, b := range map[string][]byte{"webdav-" + today + ".log": payload, "webdav-" + yesterday + ".log": []byte("old"), "webdav-" + old + ".log": []byte("expired"), "private.txt": []byte("private")} {
		if err := root.WriteFile(name, b, 0640); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(data, "secret.txt")
	if err := os.WriteFile(secret, []byte("private outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink(secret, "webdav-"+linkDate+".log"); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("private.txt", "webdav-"+insideLinkDate+".log"); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir("webdav-"+dirDate+".log", 0750); err != nil {
		t.Fatal(err)
	}
	s := newService(c, fs, root)
	server := httptest.NewTLSServer(s)
	defer server.Close()
	client := server.Client()
	// 真实 HTTPS 请求确保返回内容不受测试记录器实现影响。
	get := func(method, path, auth string, basic bool) (*http.Response, []byte) {
		t.Helper()
		r, err := http.NewRequest(method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if basic {
			r.SetBasicAuth(c.Username, c.Password)
		} else if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res, b
	}
	for _, test := range []struct {
		auth  string
		basic bool
	}{{"", false}, {"wrong", false}, {"", true}} {
		res, b := get(http.MethodGet, logAPIPath+"/"+today, test.auth, test.basic)
		if res.StatusCode != 401 || bytes.Contains(b, payload[:30]) || res.Header.Get("Cache-Control") != "no-store, private" {
			t.Fatal("越权读取", res.StatusCode)
		}
	}
	res, b := get(http.MethodGet, logAPIPath, c.Log.APIToken, false)
	var dates []string
	if res.StatusCode != 200 || json.Unmarshal(b, &dates) != nil || len(dates) != 2 || dates[0] != today || dates[1] != yesterday {
		t.Fatal("日期列表异常", res.StatusCode, string(b))
	}
	res, b = get(http.MethodGet, logAPIPath+"/"+today, c.Log.APIToken, false)
	if res.StatusCode != 200 || !bytes.Equal(b, payload) || res.Header.Get("Content-Type") != "text/plain; charset=utf-8" || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "no-store, private" || res.Header.Get("Content-Length") != strconv.Itoa(len(payload)) {
		t.Fatal("日志未完整返回", res.StatusCode, len(b))
	}
	for _, date := range []string{"2026-02-30", "../secret.txt", "%2e%2e%2fsecret.txt", "%252e%252e%252fsecret.txt", today + ".log", today + "/x", old, linkDate, insideLinkDate, dirDate, now.AddDate(0, 0, 1).Format(logDateLayout)} {
		res, _ := get(http.MethodGet, logAPIPath+"/"+date, c.Log.APIToken, false)
		if res.StatusCode != 404 {
			t.Fatalf("错误日期 %s 得到 %d", date, res.StatusCode)
		}
	}
	for _, method := range []string{"PUT", "DELETE", "POST", "PROPFIND", "HEAD"} {
		res, _ := get(method, logAPIPath+"/"+today, c.Log.APIToken, false)
		if res.StatusCode != 405 || res.Header.Get("Allow") != "GET" {
			t.Fatal("允许非只读方法", method, res.StatusCode)
		}
	}
	res, _ = get("GET", "/secret.txt", c.Log.APIToken, false)
	if res.StatusCode != 401 {
		t.Fatal("日志令牌越权访问 WebDAV")
	}
	res, b = get("GET", "/secret.txt", "", true)
	if res.StatusCode != 200 || string(b) != "private outside" {
		t.Fatal("正常 WebDAV 行为改变", res.StatusCode)
	}
	if b, err := root.ReadFile("webdav-" + today + ".log"); err != nil || !bytes.Equal(b, payload) {
		t.Fatal("日志被改动", err)
	}
}

// TestLogAPISecurity 验证禁用模式、代理标记、防暴力尝试及两种认证隔离。
func TestLogAPISecurity(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	data := t.TempDir()
	fs, err := storage.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	c := config.Config{Username: "test", Password: rand.Text() + "aB3", Log: config.LogConfig{RetentionDays: 30}, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}}
	if err := os.WriteFile(filepath.Join(data, "__logs"), []byte("dav file"), 0600); err != nil {
		t.Fatal(err)
	}
	// 默认关闭时同名文件仍由 WebDAV 处理，保证旧配置兼容。
	disabled := newService(c, fs, root)
	r := httptest.NewRequest("GET", "https://example.com/__logs", nil)
	r.SetBasicAuth(c.Username, c.Password)
	w := httptest.NewRecorder()
	disabled.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "dav file" {
		t.Fatal("禁用时改变 WebDAV 路径", w.Code)
	}
	c.Log.APIToken = rand.Text() + rand.Text()
	s := newService(c, fs, root)
	request := func(url, remote, proto, token string) int {
		r := httptest.NewRequest("GET", url, nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-Proto", proto)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	if request("http://example.com/__logs", "198.51.100.10:1234", "https", c.Log.APIToken) != 403 {
		t.Fatal("信任了伪造 HTTPS 标记")
	}
	if request("http://example.com/__logs", "192.0.2.1:1234", "https,http", c.Log.APIToken) != 403 {
		t.Fatal("信任了歧义代理标记")
	}
	if request("http://example.com/__logs", "192.0.2.1:1234", "https", c.Log.APIToken) != 200 {
		t.Fatal("可信 HTTPS 代理无法访问")
	}
	for i := 0; i < 5; i++ {
		if request("https://example.com/__logs", "198.51.100.10:1234", "", "wrong") != 401 {
			t.Fatal("失败计数异常", i)
		}
	}
	if request("https://example.com/__logs", "198.51.100.10:1234", "", c.Log.APIToken) != 429 {
		t.Fatal("未限流")
	}
	r = httptest.NewRequest("GET", "https://example.com/__logsSibling", nil)
	r.RemoteAddr = "198.51.100.10:1234"
	r.SetBasicAuth(c.Username, c.Password)
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal("日志限流影响 WebDAV", w.Code)
	}
}
