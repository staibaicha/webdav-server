package handler

import (
	"encoding/json"
	"net/http"
	"webdav-server/internal/metrics"
	"webdav-server/internal/storage"
)

type Metrics struct{ disk *storage.Disk }

type metricsDisk struct {
	TotalBytes     uint64 `json:"total_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

type MetricsResponse struct {
	metrics.Snapshot
	Disk *metricsDisk `json:"disk"`
}

// NewMetrics 构造只读系统指标处理器。
func NewMetrics(disk *storage.Disk) *Metrics { return &Metrics{disk: disk} }

// Get 只读取系统指标和数据目录所在磁盘容量，不扫描文件清单或执行命令。
func (a *Metrics) Get(w http.ResponseWriter, r *http.Request) {
	response := MetricsResponse{Snapshot: metrics.Collect(r.Context())}
	if a.disk != nil {
		if d, e := a.disk.Usage(); e == nil && d != nil {
			response.Disk = &metricsDisk{TotalBytes: d.TotalBytes, UsedBytes: d.UsedBytes, AvailableBytes: d.AvailableBytes}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}
