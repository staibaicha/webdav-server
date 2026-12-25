package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"log"
	"net/http"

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

// Run 打开数据目录并启动带超时限制的 WebDAV 服务。
func Run(c config.Config) error {
	root, err := storage.Open(c.Data)
	if err != nil {
		return err
	}
	defer root.Close()
	srv := http.Server{Addr: c.Listen, Handler: newService(c, root), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: c.Timeout, WriteTimeout: c.Timeout, IdleTimeout: time.Minute}
	log.Printf("WebDAV 监听 %s", c.Listen)
	return srv.ListenAndServe()
}
