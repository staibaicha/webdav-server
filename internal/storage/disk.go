package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path"
	"strings"
	"sync"

	"webdav-server/internal/config"

	"golang.org/x/net/webdav"
)

// Disk 将 WebDAV 文件操作限制在指定根目录内。
type Disk struct {
	root    *os.Root
	limits  config.StorageConfig
	monitor bool
	writes  sync.Mutex
}

// local 将协议路径映射为相对路径，保留 .. 供 os.Root 检查越界。
func local(name string) string {
	name = strings.Trim(name, "/")
	if name == "" {
		return "."
	}
	for _, part := range strings.Split(name, "/") {
		if reserved(part) {
			return ""
		}
	}
	return name
}

// Mkdir 创建仅服务用户可访问的目录。
func (d *Disk) Mkdir(_ context.Context, name string, _ os.FileMode) error {
	return d.root.Mkdir(local(name), 0700)
}

// OpenFile 在根目录约束下读写文件，限制新文件权限。
func (d *Disk) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	if b, ok := ctx.Value(uploadKey{}).(*uploadBody); ok && flag&os.O_TRUNC != 0 {
		return d.stage(ctx, name, b)
	}
	f, err := d.root.OpenFile(local(name), flag, 0600)
	if err != nil {
		return nil, err
	}
	return visibleFile{File: f, hideMonitor: d.monitor && path.Clean(name) == "/"}, nil
}

// Stat 查询文件属性并禁止跟随符号链接，避免递归列目录时形成环路。
func (d *Disk) Stat(_ context.Context, name string) (os.FileInfo, error) {
	info, err := d.root.Lstat(local(name))
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrPermission
	}
	return info, err
}

// RemoveAll 删除资源并保护存储根目录。
func (d *Disk) RemoveAll(_ context.Context, name string) error {
	if local(name) == "." {
		return os.ErrPermission
	}
	return d.root.RemoveAll(local(name))
}

// Rename 在同一个存储根目录内移动资源。
func (d *Disk) Rename(_ context.Context, old, newName string) error {
	if local(old) == "." || local(newName) == "." {
		return os.ErrPermission
	}
	return d.root.Rename(local(old), local(newName))
}

// Open 创建缺失的父目录并在监听前确认数据目录可用。
func Open(path string, limits config.StorageConfig, monitor bool) (*Disk, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if err = os.MkdirAll(path, 0700); err != nil {
			return nil, errors.New("无法创建数据目录，请检查父目录类型和写入权限")
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return nil, errors.New("无法访问数据目录，请检查路径和权限")
	}
	if !info.IsDir() {
		return nil, errors.New("数据路径不是普通目录，请勿使用文件或符号链接")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, errors.New("无法打开数据目录，请检查读取权限")
	}
	// 以独占方式创建随机探针，避免覆盖已有文件。
	name := ".check-" + rand.Text()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		root.Close()
		return nil, errors.New("数据目录不可写，请检查权限或磁盘空间")
	}
	f.Close()
	if root.Remove(name) != nil {
		root.Close()
		return nil, errors.New("无法删除探针，请检查数据目录删除权限")
	}
	disk := &Disk{root: root, limits: limits, monitor: monitor}
	if monitor {
		if err := disk.checkConflicts(); err != nil {
			root.Close()
			return nil, err
		}
	}
	return disk, nil
}

// Close 释放数据根目录句柄。
func (d *Disk) Close() error { return d.root.Close() }
