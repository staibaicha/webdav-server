package handler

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

type ListenerStatus struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
}

type Status struct {
	disk      *storage.Disk
	started   time.Time
	listeners []ListenerStatus
	version   string
	commit    string
}

type StatusResponse struct {
	Status        string           `json:"status"`
	StartedAt     time.Time        `json:"started_at"`
	UptimeSeconds int64            `json:"uptime_seconds"`
	Listeners     []ListenerStatus `json:"listeners"`
	Version       string           `json:"version,omitempty"`
	Commit        string           `json:"commit,omitempty"`
	storage.Inventory
	Disk *storage.DiskUsage `json:"disk"`
}

// NewStatus 记录实际端口、服务启动时间及编译版本。
func NewStatus(disk *storage.Disk, c config.Config, listeners []net.Listener) *Status {
	a := &Status{disk: disk, started: time.Now(), listeners: []ListenerStatus{}}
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
	a.setListeners(c, listeners)
	return a
}

// setListeners 从已绑定监听器取得实际端口，不返回内部地址或证书路径。
func (a *Status) setListeners(c config.Config, listeners []net.Listener) {
	for i, ln := range listeners {
		addr, ok := ln.Addr().(*net.TCPAddr)
		if !ok {
			continue
		}
		protocol := "http"
		if i == 0 && c.HTTPSListen != "" {
			protocol = "https"
		}
		a.listeners = append(a.listeners, ListenerStatus{Protocol: protocol, Port: addr.Port})
	}
}

// Get 查询只读清单和磁盘空间，返回聚合状态 JSON。
func (a *Status) Get(w http.ResponseWriter, r *http.Request) {
	if a.disk == nil {
		http.Error(w, "Status unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	inventory, err := a.disk.Snapshot(ctx)
	if err != nil {
		http.Error(w, "Status unavailable", http.StatusServiceUnavailable)
		return
	}
	disk, _ := a.disk.Usage() // 容量查询不可用时返回 null，不影响文件清单。
	result := StatusResponse{Status: "running", StartedAt: a.started.UTC(), UptimeSeconds: int64(time.Since(a.started) / time.Second), Listeners: a.listeners, Version: a.version, Commit: a.commit, Inventory: inventory, Disk: disk}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}
