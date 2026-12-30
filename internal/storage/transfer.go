package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"os"
	"strings"

	"golang.org/x/net/webdav"
)

// Transfer 将一次 COPY 或 MOVE 的目标变更延迟到可以安全提交时。
type Transfer struct {
	*Disk
	source   string
	target   string
	stageDir string
	failure  error
	nextSize int64
}

// NewTransfer 为单次请求建立隔离视图，沿用协议库的深度、锁和覆盖判定。
func (d *Disk) NewTransfer(src, dst string) *Transfer {
	return &Transfer{Disk: d, source: src, target: local(dst)}
}

// RemoveAll 拦截协议库的预删除，文件覆盖由最终重命名完成。
func (t *Transfer) RemoveAll(ctx context.Context, name string) error {
	info, err := t.Disk.Stat(ctx, name)
	if err != nil {
		return err
	}
	src, err := t.Disk.Stat(ctx, t.source)
	if err != nil {
		return err
	}
	if local(name) != t.target || !info.Mode().IsRegular() || !src.Mode().IsRegular() || os.SameFile(src, info) {
		t.failure = errConflict
		return errConflict
	}
	return nil
}

// Rename 直接执行 MOVE，拒绝跨类型替换及已取消的操作。
func (t *Transfer) Rename(ctx context.Context, old, name string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if local(name) != t.target {
		return os.ErrPermission
	}
	t.failure = t.Disk.Rename(ctx, old, name)
	return t.failure
}

// stagedName 将目标子树映射到本次独占的隐藏目录，临时内容不会进入普通列表。
func (t *Transfer) stagedName(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rel := local(name)
	if rel == "" || rel == "." || (rel != t.target && !strings.HasPrefix(rel, t.target+"/")) {
		return "", os.ErrPermission
	}
	if t.stageDir == "" {
		dir := stagePrefix + rand.Text()
		if err := t.root.Mkdir(dir, 0700); err != nil {
			return "", err
		}
		t.stageDir = dir
	}
	return t.stageDir + "/item" + strings.TrimPrefix(rel, t.target), nil
}

// Mkdir 将 COPY 创建的目录放在临时树中，失败时不发布半成品。
func (t *Transfer) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	if err := t.checkSpace(0); err != nil {
		t.failure = err
		return err
	}
	dst, err := t.stagedName(ctx, name)
	if err == nil {
		err = t.root.Mkdir(dst, 0700)
	}
	t.failure = err
	return err
}

// OpenFile 校验递归复制的每个源文件，并将写入限定在本次临时树。
func (t *Transfer) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	if flag == os.O_RDONLY {
		if err := t.CheckPath(name); err != nil {
			return nil, err
		}
		info, err := t.Disk.Stat(ctx, name)
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			// 在打开目标后端时才进行预检，让库先完成 Overwrite 和锁条件判断。
			t.nextSize = info.Size()
		}
		return t.Disk.OpenFile(ctx, name, flag, perm)
	}
	if err := t.CheckSize(t.nextSize); err != nil {
		t.failure = err
		return nil, err
	}
	dst, err := t.stagedName(ctx, name)
	if err != nil {
		t.failure = err
		return nil, err
	}
	f, err := t.root.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.failure = err
		return nil, err
	}
	return &copyFile{syncFile: f, transfer: t, ctx: ctx}, nil
}

type copyFile struct {
	syncFile
	transfer *Transfer
	ctx      context.Context
	written  int64
}

// Write 逐块核对复制量，目录复制中的每个文件独立计数。
func (f *copyFile) Write(p []byte) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := f.transfer.writeChunk(f.syncFile, f.written, p)
	f.written += int64(n)
	if err != nil {
		f.transfer.failure = err
	}
	return n, err
}

// Close 确保复制内容同步成功，保留磁盘错误以便返回正确状态码。
func (f *copyFile) Close() error {
	err := errors.Join(f.Sync(), f.syncFile.Close())
	if err != nil && f.transfer.failure == nil {
		f.transfer.failure = err
	}
	return err
}

// Finish 只在协议库完成整棵树的复制后提交，任何失败都保留目标。
func (t *Transfer) Finish(ctx context.Context, status int) int {
	if code := TransferStatus(t.failure); code != 0 {
		return code
	}
	if t.stageDir == "" || status < 200 || status >= 300 {
		return status
	}
	if err := t.checkSpace(0); err != nil {
		return TransferStatus(err)
	}
	if t.failure != nil || ctx.Err() != nil {
		return 500
	}
	if err := t.root.Rename(t.stageDir+"/item", t.target); err != nil {
		if code := TransferStatus(err); code != 0 {
			return code
		}
		return 409
	}
	return status
}

// Cleanup 仅移除本次请求创建的临时树，清理失败时保留告警。
func (t *Transfer) Cleanup() {
	if t.stageDir != "" {
		if err := t.root.RemoveAll(t.stageDir); err != nil {
			log.Print("[ERROR] 复制临时目录清理失败")
		}
	}
}
