package server

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"webdav-server/internal/config"
)

// TestLogRotation 模拟跨年换日，验证清理边界及无关文件保护。
func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	day := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	for i := range 31 {
		if err := root.WriteFile(day.AddDate(0, 0, -i).Format(logLayout), []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	keep := []string{"notes.log", "webdav-2025-02-30.log", "webdav-2020-01-01.log.bak"}
	for _, name := range keep {
		if err := root.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.Mkdir("webdav-2000-01-01.log", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("notes.log", "webdav-2001-01-01.log"); err != nil {
		t.Fatal(err)
	}
	d := dailyLog{root: root, days: 30}
	if err := d.rotate(day); err != nil {
		t.Fatal(err)
	}
	if _, err := d.file.WriteString("new"); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat("webdav-2026-12-01.log"); !os.IsNotExist(err) {
		t.Fatal("未删除第 31 天日志")
	}
	if _, err := root.Stat("webdav-2026-12-02.log"); err != nil {
		t.Fatal(err)
	}
	if err := d.rotate(day.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	defer d.file.Close()
	if d.name != "webdav-2027-01-01.log" {
		t.Fatal(d.name)
	}
	if _, err := root.Stat("webdav-2026-12-02.log"); !os.IsNotExist(err) {
		t.Fatal("换日未清理")
	}
	if b, err := root.ReadFile(day.Format(logLayout)); err != nil || string(b) != "oldnew" {
		t.Fatal("同日追加失败")
	}
	for _, name := range append(keep, "webdav-2000-01-01.log", "webdav-2001-01-01.log") {
		if _, err := root.Lstat(name); err != nil {
			t.Fatal(err)
		}
	}
}

// TestLogOutput 验证重启追加、控制台双写、目录隔离和符号链接保护。
func TestLogOutput(t *testing.T) {
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	c := config.Config{Data: t.TempDir(), Log: config.LogConfig{Dir: filepath.Join(t.TempDir(), "logs"), RetentionDays: 1}}
	for range 2 {
		_, stop, err := startLogs(c)
		if err != nil {
			t.Fatal(err)
		}
		log.Print("test message")
		stop()
	}
	path := filepath.Join(c.Log.Dir, time.Now().Format(logLayout))
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(b, buf.Bytes()) || bytes.Count(b, []byte("test message")) != 2 {
		t.Fatal("日志输出不一致", err)
	}
	c.Log.Dir = t.TempDir()
	if err := os.Symlink(path, filepath.Join(c.Log.Dir, time.Now().Format(logLayout))); err != nil {
		t.Fatal(err)
	}
	if _, stop, err := startLogs(c); err == nil {
		stop()
		t.Fatal("误写入符号链接")
	}
	c.Log.Dir = filepath.Join(c.Data, "logs")
	if _, stop, err := startLogs(c); err == nil {
		stop()
		t.Fatal("日志可通过 WebDAV 访问")
	}
}

// TestLogPermissions 验证日志目录和新日志允许同组只读，重启不改变旧日志权限。
func TestLogPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不支持 Unix 文件模式")
	}
	c := config.Config{Data: t.TempDir(), Log: config.LogConfig{Dir: filepath.Join(t.TempDir(), "logs"), RetentionDays: 30}}
	_, stop, err := startLogs(c)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	path := filepath.Join(c.Log.Dir, time.Now().Format(logLayout))
	// 通过同一进程创建探测目录和文件，取得 umask 对新权限的实际限制。
	probeDir := filepath.Join(t.TempDir(), "probe")
	if err := os.Mkdir(probeDir, 0777); err != nil {
		t.Fatal(err)
	}
	probeFile := filepath.Join(probeDir, "file")
	if err := os.WriteFile(probeFile, nil, 0666); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		path  string
		probe string
		mode  os.FileMode
	}{{c.Log.Dir, probeDir, 0750}, {path, probeFile, 0640}} {
		info, err := os.Stat(want.path)
		if err != nil {
			t.Fatal(err)
		}
		probe, err := os.Stat(want.probe)
		if err != nil {
			t.Fatal(err)
		}
		expected := want.mode & probe.Mode().Perm()
		if mode := info.Mode().Perm(); mode != expected {
			t.Fatalf("%s 权限为 %04o，期望 %04o", want.path, mode, expected)
		}
	}
	if err := os.Chmod(c.Log.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	_, stop, err = startLogs(c)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	for name, expected := range map[string]os.FileMode{path: 0600, c.Log.Dir: 0700} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != expected {
			t.Fatalf("重启改变已有日志权限：%s 为 %04o", name, mode)
		}
	}
}
