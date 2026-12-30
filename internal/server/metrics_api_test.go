package server

import (
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

// TestMetricsAPI 检验第四个监控接口的鉴权、方法、固定 JSON 结构和每日访问日志。
func TestMetricsAPI(t *testing.T) {
	data := t.TempDir()
	disk, err := storage.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	c := config.Config{Data: data, Username: "test", Password: rand.Text() + "Aa9", Log: config.LogConfig{Dir: filepath.Join(t.TempDir(), "logs"), RetentionDays: 30, APIToken: rand.Text() + rand.Text()}}
	root, stop, err := startLogs(c)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	s := newService(c, disk, root)
	request := func(method, path, scheme, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, scheme+"://example.com"+path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", metricsAPIPath, "https", ""); w.Code != 401 {
		t.Fatal("缺少鉴权", w.Code)
	}
	if w := request("GET", metricsAPIPath, "https", "wrong"); w.Code != 401 {
		t.Fatal("错误令牌", w.Code)
	}
	if w := request("GET", metricsAPIPath, "http", c.Log.APIToken); w.Code != 403 {
		t.Fatal("明文读取", w.Code)
	}
	if w := request("DELETE", metricsAPIPath, "https", c.Log.APIToken); w.Code != 405 {
		t.Fatal("无法拒绝非只读", w.Code)
	}
	w := request("GET", metricsAPIPath, "https", c.Log.APIToken)
	var got metricsResponse
	var keys map[string]json.RawMessage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || json.Unmarshal(w.Body.Bytes(), &keys) != nil || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store, private" {
		t.Fatal("指标异常", w.Code)
	}
	for _, key := range []string{"cpu_usage_percent", "memory", "disk", "system_uptime_seconds", "load_average", "processes", "network"} {
		if _, ok := keys[key]; !ok {
			t.Fatal("缺少字段", key)
		}
	}
	if !got.Processes.WebDAV || (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && (got.Disk == nil || got.Disk.TotalBytes == 0 || got.Disk.UsedBytes > got.Disk.TotalBytes || got.Disk.AvailableBytes > got.Disk.TotalBytes) {
		t.Fatal("磁盘或进程异常")
	}
	if strings.Contains(w.Body.String(), data) || strings.Contains(w.Body.String(), c.Log.APIToken) || strings.Contains(w.Body.String(), c.Password) {
		t.Fatal("泄漏路径或凭据")
	}
	for i := 0; i < 5; i++ {
		path := metricsAPIPath
		if i%2 == 0 {
			path = logAPIPath
		}
		if w := request("GET", path, "https", "wrong"); w.Code != 401 {
			t.Fatal("计数异常", w.Code)
		}
	}
	if w := request("GET", statusAPIPath, "https", c.Log.APIToken); w.Code != 429 {
		t.Fatal("监控接口未共享限流", w.Code)
	}
	entries, err := os.ReadDir(c.Log.Dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("日志文件异常", err)
	}
	b, err := os.ReadFile(filepath.Join(c.Log.Dir, entries[0].Name()))
	if err != nil || !strings.Contains(string(b), " endpoint=metrics\n") || strings.Contains(string(b), c.Log.APIToken) {
		t.Fatal("监控日志异常", err)
	}
}
