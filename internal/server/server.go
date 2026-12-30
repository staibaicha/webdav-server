package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/net/webdav"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

type service struct {
	credentials [32]byte
	proxies     []netip.Prefix
	attempts    limiter
	dav         *webdav.Handler
	logs        *logAPI
}

// newService 初始化单用户认证、进程内 WebDAV 锁和可选只读监控接口。
func newService(c config.Config, fs webdav.FileSystem, logRoot *os.Root) *service {
	s := &service{
		credentials: sha256.Sum256([]byte(c.Username + ":" + c.Password)),
		proxies:     c.TrustedProxies,
		logs:        newLogAPI(c.Log, logRoot),
		dav:         &webdav.Handler{FileSystem: fs, LockSystem: webdav.NewMemLS()},
	}
	if disk, ok := fs.(*storage.Disk); ok && s.logs != nil {
		s.logs.status = newStatusAPI(disk)
	}
	return s
}

// ServeHTTP 统一记录访问日志，并按请求路径分别执行监控或 WebDAV 认证。
func (s *service) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ip := s.clientIP(r)
	w := &response{ResponseWriter: out}
	// 仅记录固定监控路由标识，不记录实际路径、查询参数、用户名、令牌或请求正文。
	endpoint := ""
	if s.logs != nil {
		switch {
		case r.URL.Path == statusAPIPath:
			endpoint = "status"
		case r.URL.Path == logAPIPath:
			endpoint = "log_list"
		case isLogAPIPath(r.URL.Path):
			endpoint = "log_read"
		}
	}
	defer func() {
		code := w.status
		if code == 0 {
			code = 200
		}
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		suffix := ""
		if endpoint != "" {
			suffix = " endpoint=" + endpoint
		}
		log.Printf("access ip=%s scheme=%s method=%.24q status=%d response_bytes=%d duration_ms=%d%s", ip, scheme, r.Method, code, w.bytes, time.Since(start).Milliseconds(), suffix)
	}()
	if endpoint != "" {
		s.logs.serve(w, r, ip, s.secureRequest(r))
		return
	}
	u, p, ok := r.BasicAuth()
	got := sha256.Sum256([]byte(u + ":" + p))
	valid := ok && subtle.ConstantTimeCompare(got[:], s.credentials[:]) == 1
	if wait := s.attempts.check(ip, r.Header.Get("Authorization") != "", valid, time.Now()); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		return
	}
	if !valid {
		w.Header().Set("WWW-Authenticate", `Basic realm="WebDAV", charset="UTF-8"`)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodPut {
		var result *storage.UploadResult
		r, result = storage.TrackUpload(r)
		// 通过认证后才记录 WebDAV 路径，使用引号转义控制字符并排除查询串。
		defer func() {
			elapsed := time.Since(start).Milliseconds()
			quoted := strconv.Quote(r.URL.Path)
			path := quoted[1 : len(quoted)-1]
			size := fileSize(result.Written)
			if result.Committed {
				log.Printf(`[INFO] 文件写入成功
  客户端IP: %s
  文件路径: %s
  文件大小: %s
  写入耗时: %dms`, ip, path, size, elapsed)
				return
			}
			reason := result.Reason
			if reason == "" {
				reason = http.StatusText(w.status)
			}
			if reason == "" {
				reason = "请求未完成"
			}
			log.Printf(`[ERROR] 文件写入失败
  客户端IP: %s
  文件路径: %s
  已写入大小: %s
  写入耗时: %dms
  状态码: %d
  失败原因: %s`, ip, path, size, elapsed, w.status, reason)
		}()
	}
	s.dav.ServeHTTP(w, r)
}

// Run 预检全部监听地址，启动日志并共享已校验根目录，再处理两个协议的请求。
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
	logRoot, stopLogs, err := startLogs(c)
	if err != nil {
		return err
	}
	defer stopLogs()
	return serve(ctx, c, root, logRoot, listeners)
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

// serve 共享 WebDAV 认证与锁及只读监控接口，退出时统一等待在途请求。
func serve(ctx context.Context, c config.Config, fs webdav.FileSystem, logRoot *os.Root, listeners []net.Listener) error {
	handler := newService(c, fs, logRoot)
	if handler.logs != nil && handler.logs.status != nil {
		handler.logs.status.setListeners(c, listeners)
	}
	srv := http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: c.Timeout, WriteTimeout: c.Timeout, IdleTimeout: time.Minute}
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

// fileSize 按 1024 进位显示上传大小，字节保留整数。
func fileSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	size := float64(n)
	unit := "B"
	for _, u := range []string{"KB", "MB", "GB", "TB", "PB", "EB"} {
		if size < 1024 {
			break
		}
		size /= 1024
		unit = u
	}
	return fmt.Sprintf("%.2f %s", size, unit)
}
