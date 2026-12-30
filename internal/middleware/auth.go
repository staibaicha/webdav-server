package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Chain 保存共享代理配置及两套相互隔离的身份验证和失败限流状态。
type Chain struct {
	credentials     [32]byte
	token           [32]byte
	proxies         []netip.Prefix
	basicAttempts   limiter
	monitorAttempts limiter
}

// New 构造中间件，保存凭据摘要而非明文。
func New(username, password, token string, proxies []netip.Prefix) *Chain {
	return &Chain{credentials: sha256.Sum256([]byte(username + ":" + password)), token: sha256.Sum256([]byte(token)), proxies: proxies}
}

// BasicAuth 对 WebDAV 请求进行 Basic 鉴权和独立失败限流。
func (s *Chain) BasicAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		got := sha256.Sum256([]byte(u + ":" + p))
		valid := ok && subtle.ConstantTimeCompare(got[:], s.credentials[:]) == 1
		if !checkAuth(w, &s.basicAttempts, s.requestMetadata(r).ip, r.Header.Get("Authorization") != "", valid, `Basic realm="WebDAV", charset="UTF-8"`) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// MonitorAuth 对只读监控接口统一执行 HTTPS、Bearer、限流及 GET 校验。
func (s *Chain) MonitorAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, private")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !s.secureRequest(r) {
			http.Error(w, "HTTPS Required", http.StatusForbidden)
			return
		}
		values := r.Header.Values("Authorization")
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		got := sha256.Sum256([]byte(token))
		valid := len(values) == 1 && ok && strings.EqualFold(scheme, "Bearer") && subtle.ConstantTimeCompare(got[:], s.token[:]) == 1
		if !checkAuth(w, &s.monitorAttempts, s.requestMetadata(r).ip, len(values) > 0, valid, `Bearer realm="WebDAV logs"`) {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkAuth 统一处理限流响应和认证挑战，认证计数由调用方独立持有。
func checkAuth(w http.ResponseWriter, attempts *limiter, ip netip.Addr, provided, valid bool, challenge string) bool {
	if wait := attempts.check(ip, provided, valid, time.Now()); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		return false
	}
	if !valid {
		w.Header().Set("WWW-Authenticate", challenge)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

// secureRequest 仅信任 TLS 或明确配置的直连代理提供的 HTTPS 标记。
func (s *Chain) secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || len(r.Header.Values("X-Forwarded-Proto")) != 1 || !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return false
	}
	for _, prefix := range s.proxies {
		if prefix.Contains(peer.Addr().Unmap()) {
			return true
		}
	}
	return false
}
