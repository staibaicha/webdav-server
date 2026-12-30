package middleware

import (
	"context"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

type response struct {
	http.ResponseWriter
	status int
	bytes  int
}

// privateHeaders 禁止敏感文件缓存和浏览器类型嗅探。
func privateHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store, private")
	h.Set("X-Content-Type-Options", "nosniff")
}

// WriteHeader 记录首次最终响应状态，并恢复 ServeContent 错误分支清除的缓存头。
func (w *response) WriteHeader(code int) {
	if code >= 200 && w.status == 0 {
		w.status = code
	}
	privateHeaders(w.Header())
	w.ResponseWriter.WriteHeader(code)
}

// Write 追踪隐式成功状态和实际响应体字节数。
func (w *response) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

// clientIP 从直连地址逐跳回溯可信代理，忽略客户端伪造的前缀。
func (s *Chain) clientIP(r *http.Request) netip.Addr {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip := peer.Addr().Unmap()
	if len(s.proxies) == 0 {
		return ip
	}
	chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(chain) - 1; i >= 0; i-- {
		trusted := false
		for _, prefix := range s.proxies {
			if prefix.Contains(ip) {
				trusted = true
				break
			}
		}
		if !trusted {
			break
		}
		prev, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
		if err != nil || prev.Zone() != "" {
			break
		}
		ip = prev.Unmap()
	}
	return ip
}

type failures struct {
	count int
	until time.Time
}
type limiter struct {
	mu      sync.Mutex
	entries map[netip.Addr]failures
	sweep   time.Time
}

// check 在同一临界区检查封禁并更新失败次数，避免并发请求绕过阈值。
func (l *limiter) check(ip netip.Addr, provided, valid bool, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.sweep) {
		for k, v := range l.entries {
			if !now.Before(v.until) {
				delete(l.entries, k)
			}
		}
		l.sweep = now.Add(time.Minute)
	}
	v := l.entries[ip]
	if !now.Before(v.until) {
		v = failures{}
		delete(l.entries, ip)
	}
	if v.count >= 5 {
		return v.until.Sub(now)
	}
	if valid {
		delete(l.entries, ip)
		return 0
	}
	// WebDAV 客户端通常先发无凭据请求以获得认证挑战。
	if !provided {
		return 0
	}
	if v.count == 0 {
		if l.entries == nil {
			l.entries = make(map[netip.Addr]failures)
		}
		// 限制单进程内存占用，满时淘汰一条旧记录。
		if len(l.entries) >= 4096 {
			for k := range l.entries {
				delete(l.entries, k)
				break
			}
		}
		v.until = now.Add(5 * time.Minute)
	}
	v.count++
	if v.count == 5 {
		v.until = now.Add(10 * time.Minute)
	}
	l.entries[ip] = v
	return 0
}

// logAccess 在请求结束后统一记录状态及耗时，仅附加固定接口标识，不记录 URL 或凭据。
func (w *response) logAccess(r *http.Request, ip netip.Addr, endpoint string, start time.Time) {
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
}

type requestKey struct{}
type requestInfo struct {
	ip    netip.Addr
	start time.Time
}

// Access 包装响应并附加请求信息，统一在所有分支完成后写访问日志。
func (s *Chain) Access(endpoint string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		privateHeaders(out.Header())
		info := requestInfo{ip: s.clientIP(r), start: time.Now()}
		w := &response{ResponseWriter: out}
		defer w.logAccess(r, info.ip, endpoint, info.start)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, info)))
	})
}

// requestMetadata 读取访问中间件附加的请求信息，兼容独立调用。
func (s *Chain) requestMetadata(r *http.Request) requestInfo {
	if info, ok := r.Context().Value(requestKey{}).(requestInfo); ok {
		return info
	}
	return requestInfo{ip: s.clientIP(r), start: time.Now()}
}
