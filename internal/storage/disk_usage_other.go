//go:build !linux && !darwin

package storage

// Usage 在不支持原生磁盘容量查询的平台返回未知，而不是伪造数值。
func (d *Disk) Usage() (*DiskUsage, error) { return nil, nil }
