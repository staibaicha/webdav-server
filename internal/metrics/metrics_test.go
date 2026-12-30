package metrics

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCPU 验证两次采样的差值、空闲时间和 guest 排除规则。
func TestCPU(t *testing.T) {
	a, ok := parseCPU("cpu 100 20 30 200 10 5 5 0 100 20\ncpu0 1 2 3 4\n")
	if !ok {
		t.Fatal("解析失败")
	}
	b, ok := parseCPU("cpu 120 20 40 260 20 5 5 0 120 20")
	if !ok {
		t.Fatal("解析失败")
	}
	if value := cpuPercent(a, b); value == nil || *value != 30 {
		t.Fatal("CPU 百分比错误", value)
	}
	if cpuPercent(a, a) != nil || cpuPercent(b, a) != nil {
		t.Fatal("计数器无效时不应伪造数值")
	}
	if _, ok := parseCPU("cpu 1 bad 2 3"); ok {
		t.Fatal("错误输入")
	}
}

// TestProcFixture 使用独立的模拟 proc 目录验证解析与固定进程布尔字段。
func TestProcFixture(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"stat": "cpu 1 2 3 4 5 6 7 8 9 10\n", "meminfo": "MemTotal: 1000 kB\nMemAvailable: 400 kB\nMemFree: 20 kB\n", "uptime": "1234.56 123.45\n", "loadavg": "0.12 0.34 0.56 1/100 123\n", "net/dev": "Inter-| Receive | Transmit\n face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n lo: 500 0 0 0 0 0 0 0 500 0 0 0 0 0 0 0\n eth0: 100 0 0 0 0 0 0 0 200 0 0 0 0 0 0 0\n eth1: 50 0 0 0 0 0 0 0 75 0 0 0 0 0 0 0\n", "101/comm": "keepalive-mem\n", "102/comm": "xray-linux-arm64\n", "103/comm": "x-ui\n", "104/comm": "unknown-private\n", "104/cmdline": "secret-commandline", "104/environ": "secret-environment"}
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := collect(t.Context(), root, time.Millisecond)
	if got.CPUUsagePercent != nil || got.Memory == nil || got.Memory.TotalBytes != 1024000 || got.Memory.UsedBytes != 614400 || got.Memory.AvailableBytes != 409600 || got.SystemUptimeSeconds == nil || *got.SystemUptimeSeconds != 1234 || got.LoadAverage == nil || *got.LoadAverage != (Load{0.12, 0.34, 0.56}) || got.Network == nil || *got.Network != (Network{150, 275}) {
		t.Fatal("指标解析异常", got)
	}
	for _, p := range []*bool{got.Processes.KeepaliveMem, got.Processes.Xray, got.Processes.XUI} {
		if p == nil || !*p {
			t.Fatal("进程检测失败")
		}
	}
	b, e := json.Marshal(got)
	if e != nil || strings.Contains(string(b), "secret-") || strings.Contains(string(b), root) || strings.Contains(string(b), "unknown-private") {
		t.Fatal("暴露不应返回字段")
	}
	if err := os.RemoveAll(filepath.Join(root, "101")); err != nil {
		t.Fatal(err)
	}
	if p := readProcesses(t.Context(), root).KeepaliveMem; p == nil || *p {
		t.Fatal("不存在的进程状态异常")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := collect(ctx, root, time.Second); got.CPUUsagePercent != nil || got.Memory != nil {
		t.Fatal("取消后仍采集")
	}
	if parseMemory("MemTotal: 10 kB") != nil || parseUptime("NaN 2") != nil || parseLoad("1 Inf 3") != nil || parseNetwork("eth0: bad") != nil {
		t.Fatal("错误输入不应返回数值")
	}
}
