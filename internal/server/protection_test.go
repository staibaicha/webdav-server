package server

import (
	"bytes"
	"crypto/rand"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

// TestAtomicPUT 验证上传失败时旧文件保持不变，新文件和临时文件均不可见。
func TestAtomicPUT(t *testing.T) {
	dir := t.TempDir()
	fs, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	c := config.Config{Username: "test", Password: rand.Text()}
	s := newService(c, fs, nil)
	// 按指定长度提交模拟数据，覆盖未知长度和读取异常。
	put := func(path string, reader io.Reader, length int64) int {
		r := httptest.NewRequest("PUT", path, reader)
		r.ContentLength = length
		r.SetBasicAuth(c.Username, c.Password)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	if put("/a", strings.NewReader("original"), 8) != 201 {
		t.Fatal("初次上传失败")
	}
	for _, path := range []string{"/a", "/new"} {
		broken := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
		if put(path, broken, -1) < 400 || put(path, strings.NewReader("short"), 60) < 400 {
			t.Fatal("不完整上传被接受")
		}
	}
	if b, err := os.ReadFile(dir + "/a"); err != nil || string(b) != "original" {
		t.Fatal("旧内容丢失")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("残留未完成文件")
	}
	if put("/missing/a", strings.NewReader("x"), 1) != 409 {
		t.Fatal("父目录不存在")
	}
	if put("/a", strings.NewReader("changed"), -1) != 201 {
		t.Fatal("分块上传失败")
	}
	if b, err := os.ReadFile(dir + "/a"); err != nil || string(b) != "changed" {
		t.Fatal("替换失败")
	}
	if put("/empty", http.NoBody, 0) != 201 {
		t.Fatal("合法空文件上传失败")
	}
}

// TestAccess 验证认证挑战、封禁、代理信任边界和日志脱敏。
func TestAccess(t *testing.T) {
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	c := config.Config{Username: "private-user", Password: rand.Text(), TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
	fs, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	s := newService(c, fs, nil)
	// 只允许配置中的代理提供转发地址。
	send := func(peer, pass string, want int) {
		r := httptest.NewRequest("GET", "/private-file?token=private-query", nil)
		r.RemoteAddr = peer + ":1234"
		r.Header.Set("X-Forwarded-For", "192.0.2.1, 192.0.2.2")
		if pass != "" {
			r.SetBasicAuth(c.Username, pass)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
		if want == 429 && w.Header().Get("Retry-After") == "" {
			t.Fatal("缺少重试时间")
		}
	}
	for range 7 {
		send("192.0.2.3", "", 401)
	}
	for range 5 {
		send("192.0.2.3", "wrong", 401)
	}
	send("192.0.2.3", c.Password, 429)
	send("127.0.0.1", c.Password, 404)
	for _, secret := range []string{c.Username, c.Password, "private-file", "private-query", "192.0.2.1", "Basic "} {
		if strings.Contains(buf.String(), secret) {
			t.Fatal("日志包含敏感信息或伪造来源")
		}
	}
	for _, field := range []string{"ip=192.0.2.2", "ip=192.0.2.3", "status=429", "status=404", "duration_ms=", "response_bytes="} {
		if !strings.Contains(buf.String(), field) {
			t.Fatal("缺失日志字段", field)
		}
	}
}

// TestLimiter 验证成功认证清零、窗口过期和封禁自动解除。
func TestLimiter(t *testing.T) {
	var l limiter
	ip := netip.MustParseAddr("192.0.2.1")
	now := time.Now()
	for range 4 {
		l.check(ip, true, false, now)
	}
	l.check(ip, true, true, now)
	for range 4 {
		if l.check(ip, true, false, now) != 0 {
			t.Fatal("成功后未清零")
		}
	}
	now = now.Add(6 * time.Minute)
	for range 5 {
		if l.check(ip, true, false, now) != 0 {
			t.Fatal("旧失败未过期")
		}
	}
	if l.check(ip, true, true, now) != 10*time.Minute || l.check(ip, true, true, now.Add(10*time.Minute)) != 0 {
		t.Fatal("封禁时间异常")
	}
}

// TestUploadLog 检查每次已认证 PUT 只产生一条文件结果日志，并排除查询串和无权请求。
func TestUploadLog(t *testing.T) {
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	fs, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	c := config.Config{Username: "private-user", Password: rand.Text()}
	s := newService(c, fs, nil)
	for _, step := range []struct {
		path   string
		length int64
		status int
	}{
		{"/hidden", 3, 401}, {"/backup.zip", 3, 201}, {"/backup.zip", 9, 405}, {"/missing/file", 3, 409},
	} {
		r := httptest.NewRequest("PUT", step.path+"?secret=query", strings.NewReader("abc"))
		r.ContentLength = step.length
		if step.status != 401 {
			r.SetBasicAuth(c.Username, c.Password)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != step.status {
			t.Fatal(w.Code)
		}
	}
	lines := buf.String()
	if strings.Count(lines, "[INFO] 文件写入成功") != 1 || strings.Count(lines, "[ERROR] 文件写入失败") != 2 || strings.Count(lines, "access ip=") != 4 {
		t.Fatal("写入结果条数异常")
	}
	for _, want := range []string{`[INFO] 文件写入成功
  客户端IP: 192.0.2.1
  文件路径: /backup.zip
  文件大小: 3 B
  写入耗时: `, "已写入大小: 3 B", "失败原因: 上传中断或长度不符", "失败原因: 父目录不可用"} {
		if !strings.Contains(lines, want) {
			t.Fatal("日志缺少", want)
		}
	}
	for _, secret := range []string{"hidden", "secret=query", c.Username, c.Password, "Basic "} {
		if strings.Contains(lines, secret) {
			t.Fatal("日志泄漏敏感信息")
		}
	}
}

// TestFileSize 核对日志单位进位和小数位数。
func TestFileSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1024: "1.00 KB", 2464153: "2.35 MB", 1 << 30: "1.00 GB"} {
		if got := fileSize(n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
}
