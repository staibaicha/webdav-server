package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

// testTLS 为回环地址生成短期自签名证书，仅信任本次生成的证书。
func testTLS(t *testing.T, c *config.Config) *x509.CertPool {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	c.TLSCert = dir + "/cert.pem"
	c.TLSKey = dir + "/key.pem"
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err = os.WriteFile(c.TLSCert, cert, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(c.TLSKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret}), 0600); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("临时证书无效")
	}
	return roots
}

// TestModes 使用真实端口验证三种模式及启动失败处理。
func TestModes(t *testing.T) {
	const addr = "127.0.0.1:0"
	c := config.Config{Username: "test", Password: rand.Text() + "aB3", Timeout: 5 * time.Second, HTTPSListen: addr}
	if _, err := bind(c); err == nil {
		t.Fatal("未拒绝缺失证书")
	}
	roots := testTLS(t, &c)
	checkDAV(t, c, roots)
	c.Listen = "localhost:0"
	checkDAV(t, c, roots)
	if err := os.WriteFile(c.TLSKey, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := bind(c); err == nil {
		t.Fatal("私钥无效时不应降级到 HTTP")
	}
	checkDAV(t, config.Config{Listen: addr, Username: c.Username, Password: c.Password, Timeout: c.Timeout}, nil)
}

// checkDAV 通过同一服务执行文件操作，双监听时从另一协议验证锁与数据。
func checkDAV(t *testing.T, c config.Config, roots *x509.CertPool) {
	t.Helper()
	fs, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	listeners, err := bind(c)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	// 在后台运行服务，退出时检查是否优雅关闭。
	go func() { done <- serve(ctx, c, fs, nil, listeners) }()
	// 先停止服务再释放磁盘句柄。
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12}}, Timeout: 4 * time.Second}
	defer client.CloseIdleConnections()
	scheme := "http://"
	if c.HTTPSListen != "" {
		scheme = "https://"
	}
	base := scheme + listeners[0].Addr().String()
	other := base
	if len(listeners) == 2 {
		other = "http://" + listeners[1].Addr().String()
	}
	var token string
	// 验证状态码并保留锁令牌，用于显式解锁。
	request := func(host, method, path, body string, want int) string {
		t.Helper()
		r, err := http.NewRequest(method, host+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if want != 401 {
			r.SetBasicAuth(c.Username, c.Password)
		}
		switch method {
		case "MOVE":
			r.Header.Set("Destination", host+"/b")
		case "PROPFIND":
			r.Header.Set("Depth", "1")
		case "UNLOCK":
			r.Header.Set("Lock-Token", token)
		}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s got %d want %d: %v", method, resp.StatusCode, want, err)
		}
		if method == "LOCK" {
			token = resp.Header.Get("Lock-Token")
		}
		return string(b)
	}
	request(base, "GET", "/", "", 401)
	request(base, "PUT", "/a", "payload", 201)
	if !strings.Contains(request(base, "PROPFIND", "/", "", 207), "/a") {
		t.Fatal("文件未列出")
	}
	request(base, "MOVE", "/a", "", 201)
	request(base, "LOCK", "/b", `<lockinfo xmlns="DAV:"><lockscope><exclusive/></lockscope><locktype><write/></locktype></lockinfo>`, 200)
	request(other, "PUT", "/b", "blocked", 423)
	request(other, "UNLOCK", "/b", "", 204)
	if request(other, "GET", "/b", "", 200) != "payload" {
		t.Fatal("文件内容不一致")
	}
	request(other, "DELETE", "/b", "", 204)
	request(base, "GET", "/b", "", 404)
}
