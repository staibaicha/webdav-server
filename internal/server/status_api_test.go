package server

import (
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

// TestStatusAPI 验证聚合状态、相对路径、时间、磁盘和与日志/WebDAV 的鉴权隔离。
func TestStatusAPI(t *testing.T) {
	data := t.TempDir()
	disk, err := storage.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.MkdirAll(filepath.Join(data, "backups", "sync"), 0700); err != nil {
		t.Fatal(err)
	}
	backupTime := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	syncTime := backupTime.Add(time.Hour)
	for _, entry := range []struct {
		path, body string
		modified   time.Time
	}{{"backups/backup.zip", "SECRET-BACKUP-CONTENT", backupTime}, {"backups/sync/data.zip", "SYNC", syncTime}, {"other.txt", "abc", backupTime.Add(2 * time.Hour)}, {".webdav-put-123", "unfinished", syncTime.Add(time.Hour)}} {
		name := filepath.Join(data, entry.path)
		if err := os.WriteFile(name, []byte(entry.body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, entry.modified, entry.modified); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(data, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(data, "other.txt"), filepath.Join(data, "internal-link")); err != nil {
		t.Fatal(err)
	}
	c := config.Config{Username: "test", Password: rand.Text() + "Aa9", Log: config.LogConfig{APIToken: rand.Text() + rand.Text(), RetentionDays: 30}, HTTPSListen: "127.0.0.1:0", Listen: "127.0.0.1:0"}
	s := newService(c, disk, root)
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	s.logs.status.setListeners(c, []net.Listener{first, second})
	request := func(method, path, scheme, auth string, basic bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, scheme+"://example.com"+path, nil)
		if basic {
			r.SetBasicAuth(c.Username, c.Password)
		} else if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for _, auth := range []string{"", "invalid"} {
		if w := request("GET", statusAPIPath, "https", auth, false); w.Code != 401 || w.Header().Get("Cache-Control") != "no-store, private" {
			t.Fatal("未认证可读", w.Code)
		}
	}
	if w := request("GET", statusAPIPath, "https", "", true); w.Code != 401 {
		t.Fatal("Basic 权限混用", w.Code)
	}
	if w := request("GET", statusAPIPath, "http", c.Log.APIToken, false); w.Code != 403 {
		t.Fatal("明文 HTTP 可读", w.Code)
	}
	for _, method := range []string{"PUT", "DELETE", "POST", "HEAD", "PROPFIND"} {
		if w := request(method, statusAPIPath, "https", c.Log.APIToken, false); w.Code != 405 || w.Header().Get("Allow") != "GET" {
			t.Fatal("非法方法", method, w.Code)
		}
	}
	w := request("GET", statusAPIPath, "https", c.Log.APIToken, false)
	var status statusResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store, private" {
		t.Fatal("状态响应错误", w.Code)
	}
	if status.Status != "running" || status.StartedAt.IsZero() || status.UptimeSeconds < 0 || status.FileCount != 3 || status.TotalSizeBytes != int64(len("SECRET-BACKUP-CONTENT")+len("SYNC")+len("abc")) || len(status.Files) != 5 {
		t.Fatal("聚合信息错误", status.FileCount, status.TotalSizeBytes, len(status.Files))
	}
	if status.LatestBackupAt == nil || !status.LatestBackupAt.Equal(backupTime) || status.LatestSyncAt == nil || !status.LatestSyncAt.Equal(syncTime) || status.LatestFileModifiedAt == nil || !status.LatestFileModifiedAt.Equal(backupTime.Add(2*time.Hour)) {
		t.Fatal("修改时间统计错误")
	}
	if len(status.Listeners) != 2 || status.Listeners[0] != (listenerStatus{"https", first.Addr().(*net.TCPAddr).Port}) || status.Listeners[1] != (listenerStatus{"http", second.Addr().(*net.TCPAddr).Port}) {
		t.Fatal("监听端口错误", status.Listeners)
	}
	if (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && (status.Disk == nil || status.Disk.TotalBytes == 0 || status.Disk.AvailableBytes > status.Disk.TotalBytes) {
		t.Fatal("磁盘容量异常", status.Disk)
	}
	want := map[string]bool{"backups": true, "backups/sync": true, "backups/backup.zip": false, "backups/sync/data.zip": false, "other.txt": false}
	for _, f := range status.Files {
		dir, ok := want[f.Path]
		if !ok || dir != f.IsDir || f.ModifiedAt.IsZero() || (dir && f.SizeBytes != 0) {
			t.Fatal("清单错误", f)
		}
		delete(want, f.Path)
	}
	if len(want) != 0 {
		t.Fatal("清单缺失", want)
	}
	for _, secret := range []string{"SECRET-BACKUP-CONTENT", data, c.Password, c.Log.APIToken, ".webdav-put-123", "internal-link", "outside"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal("泄漏不应返回的内容")
		}
	}
	if w := request("GET", logAPIPath, "https", c.Log.APIToken, false); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal("日志 API 回归", w.Code)
	}
	for i := 0; i < 5; i++ {
		path := statusAPIPath
		if i%2 == 0 {
			path = logAPIPath
		}
		if w := request("GET", path, "https", "wrong", false); w.Code != 401 {
			t.Fatal("失败计数错误", w.Code)
		}
	}
	if w := request("GET", statusAPIPath, "https", c.Log.APIToken, false); w.Code != 429 {
		t.Fatal("未共享限流", w.Code)
	}
	if w := request("GET", "/other.txt", "https", "", true); w.Code != 200 || w.Body.String() != "abc" {
		t.Fatal("影响 WebDAV", w.Code)
	}
}

// TestStatusDisabled 验证令牌为空时不保留状态路由，仍允许访问同名 WebDAV 文件。
func TestStatusDisabled(t *testing.T) {
	data := t.TempDir()
	disk, err := storage.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if err := os.WriteFile(filepath.Join(data, "__status"), []byte("dav"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	c := config.Config{Username: "test", Password: rand.Text() + "Aa9"}
	s := newService(c, disk, root)
	r := httptest.NewRequest("GET", "https://example.com/__status", nil)
	r.SetBasicAuth(c.Username, c.Password)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "dav" {
		t.Fatal("禁用时 WebDAV 路由改变", w.Code)
	}
}
