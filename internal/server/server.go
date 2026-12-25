package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/net/webdav"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

type service struct {
	credentials [32]byte
	dav         *webdav.Handler
}

// newService 初始化单用户认证和进程内 WebDAV 锁。
func newService(c config.Config, fs webdav.FileSystem) *service {
	return &service{sha256.Sum256([]byte(c.Username + ":" + c.Password)), &webdav.Handler{FileSystem: fs, LockSystem: webdav.NewMemLS()}}
}

// ServeHTTP 在访问任何资源前验证身份，仅记录认证结果。
func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	got := sha256.Sum256([]byte(u + ":" + p))
	if !ok || subtle.ConstantTimeCompare(got[:], s.credentials[:]) != 1 {
		log.Print("认证失败")
		w.Header().Set("WWW-Authenticate", `Basic realm="WebDAV", charset="UTF-8"`)
		http.Error(w, "Unauthorized", 401)
		return
	}
	s.dav.ServeHTTP(w, r)
}

// Run 预检全部监听地址，再用同一服务处理两个协议的请求。
func Run(c config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listeners, err := bind(c)
	if err != nil {
		return err
	}
	for _, ln := range listeners {
		defer ln.Close()
	}
	root, err := storage.Open(c.Data)
	if err != nil {
		return err
	}
	defer root.Close()
	return serve(ctx, c, root, listeners)
}

// bind 在接收请求前校验证书并绑定端口，任一失败时释放已绑定的地址。
func bind(c config.Config) ([]net.Listener, error) {
	var listeners []net.Listener
	if c.HTTPSListen != "" {
		pair, err := tls.LoadX509KeyPair(c.TLSCert, c.TLSKey)
		if err != nil {
			return nil, errors.New("无法加载 HTTPS 证书或私钥，请检查文件权限、PEM 格式及密钥匹配情况")
		}
		now := time.Now()
		if pair.Leaf == nil || now.Before(pair.Leaf.NotBefore) || now.After(pair.Leaf.NotAfter) {
			return nil, errors.New("HTTPS 证书未生效或已过期")
		}
		ln, err := tls.Listen("tcp", c.HTTPSListen, &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
		if err != nil {
			return nil, err
		}
		listeners = append(listeners, ln)
	}
	if c.Listen != "" {
		ln, err := net.Listen("tcp", c.Listen)
		if err != nil {
			for _, prev := range listeners {
				prev.Close()
			}
			return nil, err
		}
		listeners = append(listeners, ln)
	}
	if len(listeners) == 0 {
		return nil, errors.New("未配置监听地址")
	}
	return listeners, nil
}

// serve 共享认证与锁，收到退出信号或监听异常时统一停止接收并等待在途请求。
func serve(ctx context.Context, c config.Config, fs webdav.FileSystem, listeners []net.Listener) error {
	srv := http.Server{Handler: newService(c, fs), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: c.Timeout, WriteTimeout: c.Timeout, IdleTimeout: time.Minute}
	done := make(chan error, len(listeners))
	for _, ln := range listeners {
		log.Printf("WebDAV 监听 %s", ln.Addr())
		// 每个监听器使用独立协程，退出时将结果交给主协程。
		go func() { done <- srv.Serve(ln) }()
	}
	var cause error
	select {
	case <-ctx.Done():
	case cause = <-done:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		srv.Close()
		return errors.Join(cause, err)
	}
	return cause
}
