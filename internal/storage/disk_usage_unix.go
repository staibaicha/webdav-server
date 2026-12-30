//go:build linux || darwin

package storage

import "syscall"

// Usage 通过数据根目录的文件描述符查询所在文件系统，避免使用外部命令或暴露路径。
func (d *Disk) Usage() (*DiskUsage, error) {
	root, err := d.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var stat syscall.Statfs_t
	if err := syscall.Fstatfs(int(root.Fd()), &stat); err != nil {
		return nil, err
	}
	block := uint64(stat.Bsize)
	total := uint64(stat.Blocks) * block
	available := uint64(stat.Bavail) * block
	if available > total {
		available = 0
	}
	free := uint64(stat.Bfree) * block
	if free > total {
		free = total
	}
	return &DiskUsage{TotalBytes: total, AvailableBytes: available, UsedBytes: total - free}, nil
}
