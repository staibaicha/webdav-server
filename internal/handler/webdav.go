package handler

import (
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"

	"golang.org/x/net/webdav"
	"webdav-server/internal/storage"
)

type davHandler struct {
	disk  *storage.Disk
	dav   webdav.Handler
	slots chan struct{}
	tree  sync.RWMutex
}

// NewWebDAV 在两个监听器间共享锁、上传名额和目录变更保护。
func NewWebDAV(disk *storage.Disk, concurrent int) http.Handler {
	return &davHandler{disk: disk, slots: make(chan struct{}, concurrent), dav: webdav.Handler{FileSystem: disk, LockSystem: webdav.NewMemLS()}}
}

// ServeHTTP 在进入协议库前统一检查路径，并限制正在进行的传输。
func (h *davHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h.disk.CheckPath(r.URL.Path); err != nil {
		http.Error(w, "Forbidden", 403)
		return
	}
	if r.Method == "PUT" || r.Method == "COPY" {
		select {
		case h.slots <- struct{}{}:
			// 请求的临时文件清理完毕后归还名额。
			defer func() { <-h.slots }()
		default:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Too Many Requests", 429)
			return
		}
		if r.Method == "PUT" {
			if err := h.disk.CheckSize(r.ContentLength); err != nil {
				http.Error(w, err.Error(), storage.TransferStatus(err))
				return
			}
		}
	}
	switch r.Method {
	case "GET", "HEAD", "POST", "OPTIONS", "PROPFIND":
		h.dav.ServeHTTP(w, r)
	case "COPY", "MOVE":
		h.transfer(w, r)
	default:
		// 排除 COPY/MOVE 在库内释放锁与发布目标之间的并发变更。
		if !h.tree.TryRLock() {
			http.Error(w, "Locked", 423)
			return
		}
		defer h.tree.RUnlock()
		if r.Method == "PUT" {
			reply := &davReply{ResponseWriter: w}
			h.dav.ServeHTTP(reply, r)
			code := reply.status
			if actual := storage.UploadStatus(r.Context()); actual != 0 {
				code = actual
			}
			reply.send(code)
			return
		}
		h.dav.ServeHTTP(w, r)
	}
}

// transfer 验证源目标关系，将覆盖判定留给共享的 WebDAV 锁和协议处理器。
func (h *davHandler) transfer(w http.ResponseWriter, r *http.Request) {
	u, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || u.Path == "" || len(r.Header.Values("Destination")) != 1 {
		http.Error(w, "Bad Request", 400)
		return
	}
	if u.Host != "" && u.Host != r.Host {
		http.Error(w, "Bad Gateway", 502)
		return
	}
	if err = h.disk.CheckPath(u.Path); err != nil {
		http.Error(w, "Forbidden", 403)
		return
	}
	src, dst := path.Clean(r.URL.Path), path.Clean(u.Path)
	a, b := strings.ToLower(src)+"/", strings.ToLower(dst)+"/"
	if src == "/" || dst == "/" || strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
		http.Error(w, "Forbidden", 403)
		return
	}
	if !h.tree.TryLock() {
		http.Error(w, "Locked", 423)
		return
	}
	defer h.tree.Unlock()
	// 统一目录末尾斜杠和点段，保证递归复制中的子路径映射一致。
	req := r.Clone(r.Context())
	req.URL.Path, req.URL.RawPath = src, ""
	u.Path, u.RawPath = dst, ""
	req.Header.Set("Destination", u.String())
	tx := h.disk.NewTransfer(src, dst)
	defer tx.Cleanup()
	dav := h.dav
	dav.FileSystem = tx
	reply := &davReply{ResponseWriter: w}
	dav.ServeHTTP(reply, req)
	reply.send(tx.Finish(req.Context(), reply.status))
}

// davReply 仅延迟 PUT、COPY 和 MOVE 的固定状态响应，保留 ETag 等响应头。
type davReply struct {
	http.ResponseWriter
	status int
}

// WriteHeader 暂存协议状态，待磁盘提交后再发送。
func (w *davReply) WriteHeader(code int) { w.status = code }

// Write 忽略库生成的状态短语，最终按实际状态统一生成。
func (w *davReply) Write(p []byte) (int, error) { return len(p), nil }

// send 发送提交后的最终结果，204 响应不写正文。
func (w *davReply) send(code int) {
	if code == 0 {
		code = 500
	}
	w.ResponseWriter.WriteHeader(code)
	if code != http.StatusNoContent {
		_, _ = w.ResponseWriter.Write([]byte(webdav.StatusText(code)))
	}
}
