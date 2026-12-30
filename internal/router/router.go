package router

import (
	"net"
	"net/http"
	"os"
	"strings"

	"webdav-server/internal/config"
	"webdav-server/internal/handler"
	"webdav-server/internal/middleware"
	"webdav-server/internal/storage"
)

const LogPath = storage.LogPath
const StatusPath = storage.StatusPath
const MetricsPath = storage.MetricsPath

type route struct {
	path      string
	parameter string
	handler   http.Handler
}

// Router 集中注册和匹配 HTTP 路由，未命中时直接交给 WebDAV，不重写协议路径。
type Router struct {
	routes   []route
	fallback http.Handler
}

// New 注册全部接口和各自的中间件，服务启动后路由表保持不变。
func New(c config.Config, disk *storage.Disk, logRoot *os.Root, listeners []net.Listener) *Router {
	m := middleware.New(c.Username, c.Password, c.Log.APIToken, c.TrustedProxies)
	r := &Router{fallback: m.Access("", m.BasicAuth(m.WebDAVOperations(handler.NewWebDAV(disk, c.Storage.MaxConcurrentUploads))))}
	if c.Log.APIToken == "" || logRoot == nil {
		return r
	}

	logs := handler.NewLogs(logRoot, c.Log.RetentionDays)
	status := handler.NewStatus(disk, c, listeners)
	metrics := handler.NewMetrics(disk)
	// 路由路径、日志标识与具体 Handler 只在这里注册一次。
	r.registerGET(m, LogPath, "", "log_list", http.HandlerFunc(logs.List))
	r.registerGET(m, LogPath+"/", "date", "log_read", http.HandlerFunc(logs.Read))
	r.registerGET(m, StatusPath, "", "status", http.HandlerFunc(status.Get))
	r.registerGET(m, MetricsPath, "", "metrics", http.HandlerFunc(metrics.Get))
	return r
}

// registerGET 为只读 GET 接口组合公共访问日志和认证，再加入路由表。
func (r *Router) registerGET(m *middleware.Chain, path, param, endpoint string, next http.Handler) {
	r.routes = append(r.routes, route{path: path, parameter: param, handler: m.Access(endpoint, m.MonitorAuth(next))})
}

// ServeHTTP 单次按原始解码路径匹配，避免 ServeMux 自动清理路径或重定向影响 WebDAV。
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	for _, entry := range r.routes {
		if entry.parameter == "" {
			if req.URL.Path != entry.path {
				continue
			}
		} else {
			value, ok := strings.CutPrefix(req.URL.Path, entry.path)
			if !ok {
				continue
			}
			req.SetPathValue(entry.parameter, value)
		}
		entry.handler.ServeHTTP(w, req)
		return
	}
	r.fallback.ServeHTTP(w, req)
}
