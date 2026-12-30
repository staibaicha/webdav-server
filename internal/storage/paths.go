package storage

import (
	"errors"
	"io"
	"log"
	"os"
	"path"
	"strings"
)

const (
	LogPath     = "/__logs"
	StatusPath  = "/__status"
	MetricsPath = "/__metrics"
)

// monitorName 统一匹配根目录下的监控名称，兼容大小写不敏感的卷。
func monitorName(name string) bool {
	return strings.EqualFold(name, LogPath[1:]) || strings.EqualFold(name, StatusPath[1:]) || strings.EqualFold(name, MetricsPath[1:])
}

// checkConflicts 检查启用监控前的同名资源，只告警，保留原始文件。
func (d *Disk) checkConflicts() error {
	dir, err := d.root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		names, err := dir.Readdirnames(256)
		for _, name := range names {
			if monitorName(name) {
				log.Printf("[WARN] 数据根目录存在监控保留名称 %q，已隐藏。请停服后迁移同名资源或关闭监控", name)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// CheckPath 检查一次解码后的协议路径，禁止上级跳转、内部名称、特殊文件与链接别名。
func (d *Disk) CheckPath(raw string) error {
	if !strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "\\\x00") {
		return os.ErrPermission
	}
	// 在做磁盘检查前先验证全部路径段；缺失的父目录下无需继续查找。
	if len(raw) > 4096 {
		return os.ErrPermission
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." || reserved(part) {
			return os.ErrPermission
		}
	}
	clean := strings.TrimPrefix(path.Clean(raw), "/")
	if clean == "" {
		return nil
	}
	first, _, _ := strings.Cut(clean, "/")
	if d.monitor && monitorName(first) {
		return os.ErrPermission
	}
	prefix := ""
	for _, part := range strings.Split(clean, "/") {
		prefix += part
		info, err := d.root.Lstat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return os.ErrPermission
		}
		prefix += "/"
	}
	return nil
}
