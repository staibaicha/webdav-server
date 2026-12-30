package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"runtime/debug"
	"time"

	"webdav-server/internal/config"
	"webdav-server/internal/storage"
)

const statusAPIPath = "/__status"

type listenerStatus struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
}

type statusAPI struct {
	disk      *storage.Disk
	started   time.Time
	listeners []listenerStatus
	version   string
	commit    string
}

type statusResponse struct {
	Status        string           `json:"status"`
	StartedAt     time.Time        `json:"started_at"`
	UptimeSeconds int64            `json:"uptime_seconds"`
	Listeners     []listenerStatus `json:"listeners"`
	Version       string           `json:"version,omitempty"`
	Commit        string           `json:"commit,omitempty"`
	storage.Inventory
	Disk *storage.DiskUsage `json:"disk"`
}

// newStatusAPI 记录服务启动时间及编译版本，不保留配置内容或凭据。
func newStatusAPI(disk *storage.Disk) *statusAPI {
	a := &statusAPI{disk: disk, started: time.Now(), listeners: []listenerStatus{}}
	if info, ok := debug.ReadBuildInfo(); ok {
		if info.Main.Version != "(devel)" {
			a.version = info.Main.Version
		}
		for _, entry := range info.Settings {
			if entry.Key == "vcs.revision" {
				a.commit = entry.Value
				break
			}
		}
	}
	return a
}

// setListeners 从已绑定监听器取得实际端口，不返回内部地址或证书路径。
func (a *statusAPI) setListeners(c config.Config, listeners []net.Listener) {
	for i, ln := range listeners {
		addr, ok := ln.Addr().(*net.TCPAddr)
		if !ok {
			continue
		}
		protocol := "http"
		if i == 0 && c.HTTPSListen != "" {
			protocol = "https"
		}
		a.listeners = append(a.listeners, listenerStatus{Protocol: protocol, Port: addr.Port})
	}
}

// serve 在认证完成后查询只读清单和磁盘空间，返回聚合状态 JSON。
func (a *statusAPI) serve(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	inventory, err := a.disk.Snapshot(ctx)
	if err != nil {
		http.Error(w, "Status unavailable", http.StatusServiceUnavailable)
		return
	}
	disk, _ := a.disk.Usage() // 容量查询不可用时返回 null，不影响文件清单。
	result := statusResponse{Status: "running", StartedAt: a.started.UTC(), UptimeSeconds: int64(time.Since(a.started) / time.Second), Listeners: a.listeners, Version: a.version, Commit: a.commit, Inventory: inventory, Disk: disk}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}
