package config

import (
	"crypto/rand"
	"os"
	"testing"
	"time"
)

// TestConfig 验证纯文件启动、环境覆盖及无效凭据。
func TestConfig(t *testing.T) {
	for _, key := range []string{"DAV_HTTPS_LISTEN", "DAV_TLS_CERT", "DAV_TLS_KEY", "DAV_LISTEN", "DAV_DATA", "DAV_USERNAME", "DAV_PASSWORD", "DAV_TIMEOUT"} {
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

// TestListeners 检查旧配置默认值、监听组合及环境覆盖。
func TestListeners(t *testing.T) {
	file := t.TempDir() + "/test.yaml"
	t.Setenv("DAV_CONFIG", file)
	for _, key := range []string{"DAV_HTTPS_LISTEN", "DAV_TLS_CERT", "DAV_TLS_KEY", "DAV_LISTEN", "DAV_TIMEOUT", "DAV_DATA"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DAV_USERNAME", "test")
	t.Setenv("DAV_PASSWORD", rand.Text()+"aB3")
	if _, err := Load(); err == nil {
		t.Fatal("指定的配置文件不存在")
	}
	// 每次只写临时监听配置，凭据由测试环境注入。
	write := func(s string) {
		if err := os.WriteFile(file, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("{}")
	c, err := Load()
	if err != nil || c.Listen != "127.0.0.1:18080" || c.HTTPSListen != "" {
		t.Fatal("旧配置不兼容", err)
	}
	for _, invalid := range []string{`listen: ""`, `https_listen: ":8443"`, `tls_key: key`, `{listen: ":8443", https_listen: ":8443", tls_cert: cert, tls_key: key}`} {
		write(invalid)
		if _, err = Load(); err == nil {
			t.Fatal("接受了无效配置", invalid)
		}
	}
	write(`{listen: "", https_listen: ":8443", tls_cert: cert, tls_key: key}`)
	c, err = Load()
	if err != nil || c.Listen != "" || c.HTTPSListen != ":8443" {
		t.Fatal("单独 HTTPS", err)
	}
	t.Setenv("DAV_LISTEN", ":8080")
	t.Setenv("DAV_HTTPS_LISTEN", ":9443")
	t.Setenv("DAV_TLS_CERT", "other.crt")
	t.Setenv("DAV_TLS_KEY", "other.key")
	c, err = Load()
	if err != nil || c.Listen != ":8080" || c.HTTPSListen != ":9443" || c.TLSCert != "other.crt" || c.TLSKey != "other.key" {
		t.Fatal("双监听环境覆盖", err)
	}
}

// TestLogConfig 验证旧配置默认值及日志保留上限。
func TestLogConfig(t *testing.T) {
	for _, key := range []string{"DAV_LOG_DIR", "DAV_LOG_RETENTION_DAYS", "DAV_LOG_API_TOKEN", "DAV_HTTPS_LISTEN", "DAV_TLS_CERT", "DAV_TLS_KEY", "DAV_LISTEN", "DAV_DATA", "DAV_TIMEOUT"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	file := t.TempDir() + "/test.yaml"
	t.Setenv("DAV_CONFIG", file)
	t.Setenv("DAV_USERNAME", "test")
	t.Setenv("DAV_PASSWORD", rand.Text()+"Aa9")
	if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil || c.Log.Dir != "./logs" || c.Log.RetentionDays != 30 || c.Log.APIToken != "" {
		t.Fatal("日志默认值异常", err)
	}
	if err := os.WriteFile(file, []byte("log: {dir: local, retention_days: 7}"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = Load()
	if err != nil || c.Log.Dir != "local" || c.Log.RetentionDays != 7 {
		t.Fatal("日志配置异常", err)
	}
	for _, s := range []string{"0", "31", "bad"} {
		t.Setenv("DAV_LOG_RETENTION_DAYS", s)
		if _, err := Load(); err == nil {
			t.Fatal("不应接受", s)
		}
	}
}

// TestLogAPIToken 验证独立令牌、配置覆盖和禁用行为，避免凭据复用。
func TestLogAPIToken(t *testing.T) {
	for _, key := range []string{"DAV_LOG_DIR", "DAV_LOG_RETENTION_DAYS", "DAV_HTTPS_LISTEN", "DAV_TLS_CERT", "DAV_TLS_KEY", "DAV_LISTEN", "DAV_DATA", "DAV_TIMEOUT", "DAV_LOG_API_TOKEN"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	file := t.TempDir() + "/config.yaml"
	t.Setenv("DAV_CONFIG", file)
	password := rand.Text() + rand.Text() + "aB3"
	token := rand.Text() + rand.Text()
	t.Setenv("DAV_USERNAME", "test")
	t.Setenv("DAV_PASSWORD", password)
	if err := os.WriteFile(file, []byte("log: {api_token: '"+token+"'}"), 0600); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(); err != nil || c.Log.APIToken != token {
		t.Fatal("令牌配置未生效", err)
	}
	for _, invalid := range []string{"short", password, "test:" + password, token + " space", token + "中"} {
		t.Setenv("DAV_LOG_API_TOKEN", invalid)
		if _, err := Load(); err == nil {
			t.Fatal("接受了不安全令牌")
		}
	}
	override := rand.Text() + rand.Text()
	t.Setenv("DAV_LOG_API_TOKEN", override)
	if c, err := Load(); err != nil || c.Log.APIToken != override {
		t.Fatal("环境覆盖未生效", err)
	}
	t.Setenv("DAV_LOG_API_TOKEN", "")
	if c, err := Load(); err != nil || c.Log.APIToken != "" {
		t.Fatal("未禁用日志 API", err)
	}
}
