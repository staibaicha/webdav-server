package storage

import (
	"context"
	"errors"
	"net/http"
	"os"
	"syscall"
)

var (
	errTooLarge = errors.New("文件超过单文件大小限制")
	errSpace    = errors.New("磁盘可用空间不足或无法查询")
	errConflict = errors.New("无法安全覆盖目标")
)

// TransferStatus 将底层容量与覆盖错误映射为 WebDAV 状态，避免返回内部路径。
func TransferStatus(err error) int {
	switch {
	case errors.Is(err, errTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, errSpace), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return http.StatusInsufficientStorage
	case errors.Is(err, errConflict):
		return http.StatusConflict
	}
	return 0
}

// checkSpace 保证本次写入后仍有预留空间，容量未知时拒绝写入。
func (d *Disk) checkSpace(n int64) error {
	usage, err := d.Usage()
	if err != nil || usage == nil || usage.AvailableBytes < uint64(d.limits.MinFreeBytes)+uint64(n) {
		return errSpace
	}
	return nil
}

// CheckSize 在接收正文或复制文件前预检大小，未知长度按零预检。
func (d *Disk) CheckSize(size int64) error {
	if size > d.limits.MaxFileBytes {
		return errTooLarge
	}
	return d.checkSpace(max(size, 0))
}

// writeChunk 一次只锁住本进程的一次空间检查和写入，避免并发写入重复使用余量。
func (d *Disk) writeChunk(f syncFile, written int64, p []byte) (int, error) {
	if int64(len(p)) > d.limits.MaxFileBytes-written {
		return 0, errTooLarge
	}
	d.writes.Lock()
	defer d.writes.Unlock()
	if err := d.checkSpace(int64(len(p))); err != nil {
		return 0, err
	}
	return f.Write(p)
}

// UploadStatus 读取当前 PUT 的真实错误，补偿协议库将复制错误统一返回 405 的行为。
func UploadStatus(ctx context.Context) int {
	body, _ := ctx.Value(uploadKey{}).(*uploadBody)
	if body == nil {
		return 0
	}
	return body.status
}

// fail 记录安全的失败原因，保留首次写入错误。
func (b *uploadBody) fail(err error) {
	if b.status != 0 {
		return
	}
	b.status = TransferStatus(err)
	switch b.status {
	case http.StatusRequestEntityTooLarge:
		b.Reason = errTooLarge.Error()
	case http.StatusInsufficientStorage:
		b.Reason = errSpace.Error()
	default:
		if errors.Is(err, os.ErrPermission) {
			b.Reason = "目标不可写"
		}
	}
}
