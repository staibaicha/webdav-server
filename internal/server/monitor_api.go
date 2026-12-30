package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

type monitorAPI struct {
	token    [32]byte
	attempts limiter
	mux      *http.ServeMux
	logs     *logAPI
	status   *statusAPI
}

// newMonitorAPI 统一注册监控路由，各接口独立处理业务，共享只读鉴权。
func newMonitorAPI(c config.LogConfig, root *os.Root, disk *storage.Disk) *monitorAPI {
	if c.APIToken == "" || root == nil {
		return nil
	}
	m := &monitorAPI{token: sha256.Sum256([]byte(c.APIToken)), mux: http.NewServeMux(), logs: &logAPI{root: root, days: c.RetentionDays}}
	m.mux.HandleFunc(logAPIPath, m.logs.listHTTP)
	m.mux.HandleFunc(logAPIPath+"/", m.logs.readHTTP)
	if disk != nil {
		m.status = newStatusAPI(disk)
		m.mux.HandleFunc(statusAPIPath, m.status.serve)
	} else {
		m.mux.HandleFunc(statusAPIPath, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Status unavailable", http.StatusServiceUnavailable)
		})
	}
	metrics := &metricsAPI{disk: disk}
	m.mux.HandleFunc(metricsAPIPath, metrics.serve)
	return m
}

// monitoringEndpoint 返回固定路由标签，其他路径原样交给 WebDAV。
func monitoringEndpoint(path string) string {
	switch {
	case path == logAPIPath:
		return "log_list"
	case strings.HasPrefix(path, logAPIPath+"/"):
		return "log_read"
	case path == statusAPIPath:
		return "status"
	case path == metricsAPIPath:
		return "metrics"
	}
	return ""
}

// secureRequest 仅信任 TLS 或明确配置的直连代理提供的 HTTPS 标记。
func (s *service) secureRequest(r *http.Request) bool {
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

// serve 在 ServeMux 分发前统一执行 HTTPS、Bearer 鉴权、失败限速与只读方法校验。
func (m *monitorAPI) serve(w http.ResponseWriter, r *http.Request, ip netip.Addr, secure bool, endpoint string) {
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !secure {
		http.Error(w, "HTTPS Required", http.StatusForbidden)
		return
	}
	values := r.Header.Values("Authorization")
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	got := sha256.Sum256([]byte(token))
	valid := len(values) == 1 && ok && strings.EqualFold(scheme, "Bearer") && subtle.ConstantTimeCompare(got[:], m.token[:]) == 1
	if wait := m.attempts.check(ip, len(values) > 0, valid, time.Now()); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		return
	}
	if !valid {
		w.Header().Set("WWW-Authenticate", `Bearer realm="WebDAV logs"`)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	// 必须先拒绝非法日期和穿越路径，防止 ServeMux 自动清理路径后重定向。
	if endpoint == "log_read" && !m.logs.allowedDate(strings.TrimPrefix(r.URL.Path, logAPIPath+"/"), time.Now()) {
		http.NotFound(w, r)
		return
	}
	m.mux.ServeHTTP(w, r)
}
