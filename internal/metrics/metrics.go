package metrics

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Memory 表示内存容量，已用按总量减可用计算。
type Memory struct {
	TotalBytes     uint64 `json:"total_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

type Load struct {
	One     float64 `json:"one"`
	Five    float64 `json:"five"`
	Fifteen float64 `json:"fifteen"`
}

type Network struct {
	RXBytes uint64 `json:"rx_bytes"`
	TXBytes uint64 `json:"tx_bytes"`
}

type Processes struct {
	WebDAV       bool  `json:"webdav"`
	KeepaliveMem *bool `json:"keepalive_mem"`
	Xray         *bool `json:"xray"`
	XUI          *bool `json:"x_ui"`
}

// Snapshot 仅包含系统指标和固定进程存在性，不包含主机路径或进程参数。
type Snapshot struct {
	CPUUsagePercent     *float64  `json:"cpu_usage_percent"`
	Memory              *Memory   `json:"memory"`
	SystemUptimeSeconds *uint64   `json:"system_uptime_seconds"`
	LoadAverage         *Load     `json:"load_average"`
	Processes           Processes `json:"processes"`
	Network             *Network  `json:"network"`
}

// Collect 在 Linux 读取固定 proc 文件；其他平台返回未知指标，不执行命令。
func Collect(ctx context.Context) Snapshot {
	if runtime.GOOS != "linux" {
		return Snapshot{Processes: Processes{WebDAV: true}}
	}
	return collect(ctx, "/proc", 200*time.Millisecond)
}

// collect 使用两次 CPU 计数采样，随后获取内存、运行时间、负载、进程和网络指标。
func collect(ctx context.Context, proc string, interval time.Duration) Snapshot {
	result := Snapshot{Processes: Processes{WebDAV: true}}
	first, ok := readCPU(proc)
	if ok {
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result
		case <-timer.C:
		}
		if second, ok := readCPU(proc); ok {
			result.CPUUsagePercent = cpuPercent(first, second)
		}
	}
	if ctx.Err() != nil {
		return result
	}
	if b, e := os.ReadFile(filepath.Join(proc, "meminfo")); e == nil {
		result.Memory = parseMemory(string(b))
	}
	if b, e := os.ReadFile(filepath.Join(proc, "uptime")); e == nil {
		result.SystemUptimeSeconds = parseUptime(string(b))
	}
	if b, e := os.ReadFile(filepath.Join(proc, "loadavg")); e == nil {
		result.LoadAverage = parseLoad(string(b))
	}
	if b, e := os.ReadFile(filepath.Join(proc, "net", "dev")); e == nil {
		result.Network = parseNetwork(string(b))
	}
	result.Processes = readProcesses(ctx, proc)
	return result
}

type cpuCounters struct{ total, idle uint64 }

// readCPU 只解析 /proc/stat 第一行的聚合 CPU 计数，不重复计入 guest 时间。
func readCPU(proc string) (cpuCounters, bool) {
	b, e := os.ReadFile(filepath.Join(proc, "stat"))
	if e != nil {
		return cpuCounters{}, false
	}
	return parseCPU(string(b))
}

// parseCPU 累加 user、nice、system、idle、iowait、irq、softirq、steal 计数。
func parseCPU(s string) (cpuCounters, bool) {
	line, _, _ := strings.Cut(s, "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return cpuCounters{}, false
	}
	var c cpuCounters
	for i, v := range f[1:min(len(f), 9)] {
		n, e := strconv.ParseUint(v, 10, 64)
		if e != nil {
			return cpuCounters{}, false
		}
		c.total += n
		if i == 3 || i == 4 {
			c.idle += n
		}
	}
	return c, true
}

// cpuPercent 按两个样本总计数和空闲计数的差值计算繁忙百分比。
func cpuPercent(a, b cpuCounters) *float64 {
	if b.total <= a.total || b.idle < a.idle {
		return nil
	}
	total, idle := b.total-a.total, b.idle-a.idle
	if idle > total {
		return nil
	}
	v := 100 * float64(total-idle) / float64(total)
	return &v
}

// parseMemory 只使用 MemTotal、MemAvailable，单位从 KiB 转换为字节。
func parseMemory(s string) *Memory {
	var total, available uint64
	var haveTotal, haveAvailable bool
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[2] != "kB" {
			continue
		}
		switch f[0] {
		case "MemTotal:", "MemAvailable:":
			n, e := strconv.ParseUint(f[1], 10, 64)
			if e != nil || n > math.MaxUint64/1024 {
				continue
			}
			if f[0] == "MemTotal:" {
				total = n * 1024
				haveTotal = true
			} else {
				available = n * 1024
				haveAvailable = true
			}
		}
	}
	if !haveTotal || !haveAvailable || total == 0 || available > total {
		return nil
	}
	return &Memory{total, total - available, available}
}

// parseUptime 仅返回系统运行时长整秒，拒绝非有限或负数。
func parseUptime(s string) *uint64 {
	f := strings.Fields(s)
	if len(f) == 0 {
		return nil
	}
	n, e := strconv.ParseFloat(f[0], 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n >= float64(math.MaxUint64) {
		return nil
	}
	v := uint64(n)
	return &v
}

// parseLoad 返回 1、5、15 分钟系统负载，不返回其他 proc 字段。
func parseLoad(s string) *Load {
	f := strings.Fields(s)
	if len(f) < 3 {
		return nil
	}
	var v [3]float64
	for i := range v {
		n, e := strconv.ParseFloat(f[i], 64)
		if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
			return nil
		}
		v[i] = n
	}
	return &Load{v[0], v[1], v[2]}
}

// parseNetwork 汇总非回环接口的累计收发字节，不输出接口名。
func parseNetwork(s string) *Network {
	var result Network
	found := false
	for _, line := range strings.Split(s, "\n") {
		name, raw, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "lo" {
			continue
		}
		f := strings.Fields(raw)
		if len(f) < 16 {
			return nil
		}
		rx, e := strconv.ParseUint(f[0], 10, 64)
		tx, e2 := strconv.ParseUint(f[8], 10, 64)
		if e != nil || e2 != nil || math.MaxUint64-result.RXBytes < rx || math.MaxUint64-result.TXBytes < tx {
			return nil
		}
		result.RXBytes += rx
		result.TXBytes += tx
		found = true
	}
	if !found {
		return nil
	}
	return &result
}

// readProcesses 只检查数字 PID 的 comm 名称并匹配固定允许列表，不读命令行或环境变量。
func readProcesses(ctx context.Context, proc string) Processes {
	result := Processes{WebDAV: true}
	entries, e := os.ReadDir(proc)
	if e != nil {
		return result
	}
	var keepalive, xray, xui bool
	incomplete := false
	for _, entry := range entries {
		if ctx.Err() != nil {
			incomplete = true
			break
		}
		if !entry.IsDir() {
			continue
		}
		if _, e := strconv.ParseUint(entry.Name(), 10, 64); e != nil {
			continue
		}
		b, e := os.ReadFile(filepath.Join(proc, entry.Name(), "comm"))
		if e != nil {
			if !os.IsNotExist(e) {
				incomplete = true
			}
			continue
		}
		switch strings.TrimSpace(string(b)) {
		case "keepalive-mem":
			keepalive = true
		case "xray", "xray-linux-arm64", "xray-linux-amd64", "xray-linux-arm6", "xray-linux-amd6":
			xray = true
		case "x-ui", "3x-ui":
			xui = true
		}
	}
	if !incomplete || keepalive {
		result.KeepaliveMem = &keepalive
	}
	if !incomplete || xray {
		result.Xray = &xray
	}
	if !incomplete || xui {
		result.XUI = &xui
	}
	return result
}
