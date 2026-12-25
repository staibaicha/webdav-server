package config

import (
	"crypto/rand"
	"os"
	"testing"
	"time"
)

// TestConfig 验证纯文件启动、环境覆盖及无效凭据。
func TestConfig(t *testing.T) {
	for _, key := range []string{"DAV_LISTEN", "DAV_DATA", "DAV_USERNAME", "DAV_PASSWORD", "DAV_TIMEOUT"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DAV_CONFIG", "../../config.example.yaml")
	if _, err := Load(); err == nil {
		t.Fatal("示例密码未被拒绝")
	}
	file := t.TempDir() + "/config.yaml"
	pass := rand.Text() + "aB3"
	if err := os.WriteFile(file, []byte("username: test\npassword: "+pass+"\nlisten: localhost:9090\ndata: store\ntimeout: 2m\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DAV_CONFIG", file)
	c, err := Load()
	if err != nil || c.Username != "test" || c.Password != pass || c.Data != "store" || c.Timeout != 2*time.Minute || c.Listen != "localhost:9090" {
		t.Fatal("读取配置失败", err)
	}
	t.Setenv("DAV_PASSWORD", pass+"x")
	t.Setenv("DAV_USERNAME", "other")
	t.Setenv("DAV_TIMEOUT", "30s")
	t.Setenv("DAV_LISTEN", "localhost:9999")
	t.Setenv("DAV_DATA", "other")
	c, err = Load()
	if err != nil || c.Username != "other" || c.Password != pass+"x" || c.Data != "other" || c.Listen != "localhost:9999" || c.Timeout != 30*time.Second {
		t.Fatal("覆盖失败", err)
	}
	t.Setenv("DAV_PASSWORD", "")
	if _, err := Load(); err == nil {
		t.Fatal("空密码")
	}
	t.Setenv("DAV_PASSWORD", pass)
	t.Setenv("DAV_USERNAME", "")
	if _, err := Load(); err == nil {
		t.Fatal("空用户名")
	}
}
