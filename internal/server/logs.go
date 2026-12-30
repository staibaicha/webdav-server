package server

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"webdav-server/internal/config"
)

const logLayout = "webdav-2006-01-02.log"

type dailyLog struct {
	mu   sync.Mutex
	root *os.Root
	days int
	name string
	file *os.File
}

// startLogs 启用控制台和文件双写，返回已校验的日志根目录并在服务退出时恢复原输出。
func startLogs(c config.Config) (*os.Root, func(), error) {
	if err := os.MkdirAll(c.Log.Dir, 0750); err != nil {
		return nil, nil, err
	}
	// 检查真实目录及其祖先，避免通过符号链接或大小写别名暴露日志。
	data, err := os.Stat(c.Data)
	if err != nil {
		return nil, nil, err
	}
	dir, err := filepath.Abs(c.Log.Dir)
	if err != nil {
		return nil, nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, nil, err
	}
	for p := dir; ; p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err != nil {
			return nil, nil, err
		}
		if os.SameFile(data, info) {
			return nil, nil, errors.New("日志目录不能位于 WebDAV 数据目录内")
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	d := &dailyLog{root: root, days: c.Log.RetentionDays}
	if err = d.rotate(time.Now()); err != nil {
		root.Close()
		return nil, nil, err
	}
	prev := log.Writer()
	log.SetOutput(io.MultiWriter(d, prev))
	stop, done := make(chan struct{}), make(chan struct{})
	// 无访问时也在本地午夜执行清理。
	go func() {
		defer close(done)
		for {
			now := time.Now()
			midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
			timer := time.NewTimer(time.Until(midnight))
			select {
			case <-stop:
				timer.Stop()
				return
			case <-timer.C:
				d.mu.Lock()
				if err := d.rotate(time.Now()); err != nil {
					fmt.Fprintln(os.Stderr, "日志轮转失败", err)
				}
				d.mu.Unlock()
			}
		}
	}()
	// 等待定时任务停止后关闭文件，避免与轮转并发。
	return root, func() {
		log.SetOutput(prev)
		close(stop)
		<-done
		d.file.Close()
		root.Close()
	}, nil
}

// Write 在午夜定时器尚未执行时也能把首条日志写到正确日期。
func (d *dailyLog) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	err := d.rotate(time.Now())
	if err == nil {
		_, err = d.file.Write(p)
	}
	if err != nil {
		// 不调用标准日志器，防止递归；让 MultiWriter 继续输出控制台。
		fmt.Fprintln(os.Stderr, "日志文件写入失败", err)
	}
	return len(p), nil
}

// rotate 同日追加，换日先打开新文件，调用方负责串行化。
func (d *dailyLog) rotate(now time.Time) error {
	name := now.Format(logLayout)
	if name == d.name {
		return nil
	}
	info, err := d.root.Lstat(name)
	if err == nil && !info.Mode().IsRegular() {
		return errors.New("当日日志必须为普通文件")
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := d.root.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0640)
	if err != nil {
		return err
	}
	if d.file != nil {
		d.file.Close()
	}
	d.file, d.name = f, name
	if err := d.prune(now); err != nil {
		fmt.Fprintln(os.Stderr, "过期日志清理失败", err)
	}
	return nil
}

// prune 只清理日期严格匹配的普通日志，保留今天和之前指定天数。
func (d *dailyLog) prune(now time.Time) error {
	cutoff := now.AddDate(0, 0, 1-d.days).Format(logLayout)
	dir, err := d.root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	var first error
	for _, entry := range entries {
		name := entry.Name()
		if name >= cutoff || !entry.Type().IsRegular() {
			continue
		}
		date, err := time.Parse(logLayout, name)
		if err != nil || date.Format(logLayout) != name {
			continue
		}
		if err := d.root.Remove(name); err != nil && first == nil {
			first = err
		}
	}
	return first
}
