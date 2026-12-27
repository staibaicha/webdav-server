package storage

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/net/webdav"
)

const stagePrefix = ".webdav-put-"

type uploadKey struct{}

// UploadResult 只向日志层提供实际写入量、提交结果及脱敏原因。
type UploadResult struct {
	Written   int64
	Committed bool
	Reason    string
}

type uploadBody struct {
	UploadResult
	io.ReadCloser
	expected, read int64
	complete       bool
}

// TrackUpload 将请求体读取状态传给存储层，保留 WebDAV 原有的锁检查。
func TrackUpload(r *http.Request) (*http.Request, *UploadResult) {
	body := &uploadBody{ReadCloser: r.Body, expected: r.ContentLength}
	req := r.WithContext(context.WithValue(r.Context(), uploadKey{}, body))
	req.Body = body
	return req, &body.UploadResult
}

// Read 仅在正常读到结尾且长度匹配时标记完成，兼容分块传输。
func (b *uploadBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	b.complete = err == io.EOF && (b.expected < 0 || b.expected == b.read)
	return n, err
}

type syncFile interface {
	webdav.File
	Sync() error
}

type upload struct {
	syncFile
	root         *os.Root
	ctx          context.Context
	body         *uploadBody
	temp, target string
	failed       bool
}

// stage 在数据根目录独占创建临时文件，避免打开目标时提前截断旧内容。
func (d Disk) stage(ctx context.Context, name string, b *uploadBody) (webdav.File, error) {
	b.Reason = "目标路径不可用"
	target := local(name)
	if target == "." || target == "" {
		return nil, os.ErrPermission
	}
	info, err := d.Stat(ctx, name)
	if err == nil && !info.Mode().IsRegular() {
		return nil, os.ErrPermission
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	// 父目录缺失时保持 WebDAV 的 409 响应，避免白白接收整个请求体。
	if os.IsNotExist(err) {
		b.Reason = "父目录不可用"
		parent, _ := path.Split(target)
		if parent != "" {
			dir, err := d.root.Stat(parent)
			if err != nil {
				return nil, err
			}
			if !dir.IsDir() {
				return nil, os.ErrNotExist
			}
		}
	}
	b.Reason = "无法创建临时文件"
	temp := stagePrefix + rand.Text()
	f, err := d.root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	b.Reason = "上传中断或长度不符"
	return &upload{syncFile: f, root: d.root, ctx: ctx, body: b, temp: temp, target: target}, nil
}

// Write 记录实际写入量，阻止短写或磁盘错误后提交。
func (u *upload) Write(p []byte) (int, error) {
	n, err := u.syncFile.Write(p)
	u.body.Written += int64(n)
	if n != len(p) || err != nil {
		u.body.Reason = "临时文件写入失败"
		u.failed = true
	}
	return n, err
}

// Close 在 WebDAV 释放写锁之前提交完整文件，失败时只清理临时文件。
func (u *upload) Close() error {
	defer u.root.Remove(u.temp)
	// 上游即使复制失败也会调用 Close，必须同时核对输入与输出。
	if !u.body.complete || u.failed || u.body.Written != u.body.read || u.ctx.Err() != nil {
		u.syncFile.Close()
		return io.ErrUnexpectedEOF
	}
	if err := u.Sync(); err != nil {
		u.body.Reason = "磁盘同步失败"
		u.syncFile.Close()
		return err
	}
	if err := u.syncFile.Close(); err != nil {
		u.body.Reason = "临时文件关闭失败"
		return err
	}
	if err := u.ctx.Err(); err != nil {
		return err
	}
	if err := u.root.Rename(u.temp, u.target); err != nil {
		u.body.Reason = "原子替换失败"
		return err
	}
	// 只有重命名成功才能确认目标文件已经可见。
	u.body.Committed = true
	u.body.Reason = ""
	return nil
}

type visibleFile struct{ webdav.File }

// Readdir 在目录查询与递归复制时隐藏未提交的上传。
func (f visibleFile) Readdir(n int) ([]os.FileInfo, error) {
	for {
		entries, err := f.File.Readdir(n)
		// 过滤临时文件，避免客户端把它们当成备份。
		entries = slices.DeleteFunc(entries, func(i os.FileInfo) bool { return reserved(i.Name()) })
		if n <= 0 || len(entries) > 0 || err != nil {
			return entries, err
		}
	}
}

// reserved 在大小写不敏感的磁盘上也保护内部文件名。
func reserved(name string) bool { return strings.HasPrefix(strings.ToLower(name), stagePrefix) }
