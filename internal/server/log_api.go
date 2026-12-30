package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"webdav-server/internal/config"
)

const logAPIPath = "/__logs"
const logDateLayout = "2006-01-02"

type logAPI struct {
	root     *os.Root
	days     int
	token    [32]byte
	attempts limiter
	status   *statusAPI
}

// newLogAPI 只在配置独立令牌且日志根目录可用时启用接口，不保存明文令牌。
func newLogAPI(c config.LogConfig, root *os.Root) *logAPI {
	if c.APIToken == "" || root == nil {
		return nil
	}
	return &logAPI{root: root, days: c.RetentionDays, token: sha256.Sum256([]byte(c.APIToken))}
}

// isLogAPIPath 仅在启用时保留只读监控路径，不改变其他 WebDAV 路径。
func isLogAPIPath(path string) bool {
	return path == statusAPIPath || path == logAPIPath || strings.HasPrefix(path, logAPIPath+"/")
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

// serve 为日志和状态接口共享独立只读令牌、失败限流及 HTTPS 校验。
func (a *logAPI) serve(w http.ResponseWriter, r *http.Request, ip netip.Addr, secure bool) {
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !secure {
		http.Error(w, "HTTPS Required", http.StatusForbidden)
		return
	}
	values := r.Header.Values("Authorization")
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	got := sha256.Sum256([]byte(token))
	valid := len(values) == 1 && ok && strings.EqualFold(scheme, "Bearer") && subtle.ConstantTimeCompare(got[:], a.token[:]) == 1
	if wait := a.attempts.check(ip, len(values) > 0, valid, time.Now()); wait > 0 {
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
	if r.URL.Path == statusAPIPath {
		if a.status == nil {
			http.Error(w, "Status unavailable", http.StatusServiceUnavailable)
			return
		}
		a.status.serve(w, r)
		return
	}
	now := time.Now()
	if r.URL.Path == logAPIPath {
		a.list(w, now)
		return
	}
	date := strings.TrimPrefix(r.URL.Path, logAPIPath+"/")
	if !a.allowedDate(date, now) {
		http.NotFound(w, r)
		return
	}
	a.read(w, r, "webdav-"+date+".log")
}

// allowedDate 只允许真实且在当前日志保留范围内的日期，不接受任意文件名。
func (a *logAPI) allowedDate(date string, now time.Time) bool {
	parsed, err := time.Parse(logDateLayout, date)
	return err == nil && parsed.Format(logDateLayout) == date && date >= now.AddDate(0, 0, 1-a.days).Format(logDateLayout) && date <= now.Format(logDateLayout)
}

// list 仅列出根目录下符合日期和普通文件条件的日志，按日期倒序排列。
func (a *logAPI) list(w http.ResponseWriter, now time.Time) {
	dir, err := a.root.Open(".")
	if err != nil {
		http.Error(w, "Log unavailable", http.StatusInternalServerError)
		return
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		http.Error(w, "Log unavailable", http.StatusInternalServerError)
		return
	}
	dates := []string{}
	for _, entry := range entries {
		date, ok := strings.CutPrefix(entry.Name(), "webdav-")
		date, suffix := strings.CutSuffix(date, ".log")
		if ok && suffix && entry.Type().IsRegular() && a.allowedDate(date, now) {
			dates = append(dates, date)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(dates)
}

// read 通过已验证的日志根目录读取普通文件，拒绝符号链接及换名竞争。
func (a *logAPI) read(w http.ResponseWriter, r *http.Request, name string) {
	before, err := a.root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := a.root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	after, lastErr := a.root.Lstat(name)
	// 比较打开前后文件身份，避免读取被替换的路径或链接目标。
	if err != nil || lastErr != nil || !info.Mode().IsRegular() || !after.Mode().IsRegular() || !os.SameFile(before, info) || !os.SameFile(after, info) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	// 活跃日志可能继续追加，仅传输打开时的完整快照，不追逐后续写入。
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, f, info.Size())
}
