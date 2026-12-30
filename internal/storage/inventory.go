package storage

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

// FileMetadata 仅包含存储根目录下资源的相对路径和文件属性。
type FileMetadata struct {
	Path       string    `json:"path"`
	SizeBytes  int64     `json:"size_bytes"`
	ModifiedAt time.Time `json:"modified_at"`
	IsDir      bool      `json:"is_dir"`
}

// Inventory 汇总已提交的普通文件和目录，不打开任何备份文件内容。
type Inventory struct {
	Files                []FileMetadata `json:"files"`
	FileCount            int            `json:"file_count"`
	TotalSizeBytes       int64          `json:"total_size_bytes"`
	LatestFileModifiedAt *time.Time     `json:"latest_file_modified_at"`
	LatestBackupAt       *time.Time     `json:"latest_backup_at"`
	LatestSyncAt         *time.Time     `json:"latest_sync_at"`
}

// DiskUsage 描述数据目录所在文件系统容量及当前用户可用空间。
type DiskUsage struct {
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
	UsedBytes      uint64 `json:"-"`
}

// Snapshot 使用已打开的存储根目录生成清单，忽略链接、特殊文件和临时上传。
func (d *Disk) Snapshot(ctx context.Context) (Inventory, error) {
	result := Inventory{Files: []FileMetadata{}}
	err := fs.WalkDir(d.root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 并发删除或移动后忽略已消失资源。
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if reserved(path.Base(name)) || (d.monitor && monitorName(name)) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.root.Lstat(name)
		if os.IsNotExist(err) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if err != nil {
			return err
		}
		// 避免跟随符号链接，目录若在遍历期间发生变化则停止进入。
		if !info.Mode().IsRegular() && !info.IsDir() || entry.IsDir() != info.IsDir() {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if len(result.Files) >= 100000 {
			return errors.New("状态清单超过条目上限")
		}
		mtime := info.ModTime().UTC()
		file := FileMetadata{Path: name, ModifiedAt: mtime, IsDir: info.IsDir()}
		if !file.IsDir {
			file.SizeBytes = info.Size()
			result.FileCount++
			result.TotalSizeBytes += file.SizeBytes
			newest(&result.LatestFileModifiedAt, mtime)
			if strings.HasPrefix(name, "backups/sync/") {
				newest(&result.LatestSyncAt, mtime)
			} else if strings.HasPrefix(name, "backups/") {
				newest(&result.LatestBackupAt, mtime)
			}
		}
		result.Files = append(result.Files, file)
		return nil
	})
	return result, err
}

// newest 更新当前分类下最大的文件修改时间。
func newest(target **time.Time, value time.Time) {
	if *target == nil || value.After(**target) {
		*target = &value
	}
}
