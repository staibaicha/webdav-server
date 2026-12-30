package server

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const logAPIPath = "/__logs"
const logDateLayout = "2006-01-02"

type logAPI struct {
	root *os.Root
	days int
}

// listHTTP 将日志日期列表交给统一监控路由。
func (a *logAPI) listHTTP(w http.ResponseWriter, r *http.Request) { a.list(w, time.Now()) }

// readHTTP 对有效的日期只读取原始日志文件。
func (a *logAPI) readHTTP(w http.ResponseWriter, r *http.Request) {
	date := strings.TrimPrefix(r.URL.Path, logAPIPath+"/")
	if !a.allowedDate(date, time.Now()) {
		http.NotFound(w, r)
		return
	}
	a.read(w, r, "webdav-"+date+".log")
}

// allowedDate 只允许真实且在当前日志保留范围内的日期，不接受任意文件名。
func (a *logAPI) allowedDate(date string, now time.Time) bool {
	parsed, err := time.Parse(logDateLayout, date)
	return err == nil && parsed.Format(logDateLayout) == date && date >= now.AddDate(0, 0, 1-a.days).Format(logDateLayout) && date <= now.Format(logDateLayout)
}

// list 仅列出根目录下符合日期和普通文件条件的日志，按日期倒序排列。
func (a *logAPI) list(w http.ResponseWriter, now time.Time) {
	dir, err := a.root.Open(".")
	if err != nil {
		http.Error(w, "Log unavailable", http.StatusInternalServerError)
		return
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		http.Error(w, "Log unavailable", http.StatusInternalServerError)
		return
	}
	dates := []string{}
	for _, entry := range entries {
		date, ok := strings.CutPrefix(entry.Name(), "webdav-")
		date, suffix := strings.CutSuffix(date, ".log")
		if ok && suffix && entry.Type().IsRegular() && a.allowedDate(date, now) {
			dates = append(dates, date)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(dates)
}

// read 通过已验证的日志根目录读取普通文件，拒绝符号链接及换名竞争。
func (a *logAPI) read(w http.ResponseWriter, r *http.Request, name string) {
	before, err := a.root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := a.root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	after, lastErr := a.root.Lstat(name)
	// 比较打开前后文件身份，避免读取被替换的路径或链接目标。
	if err != nil || lastErr != nil || !info.Mode().IsRegular() || !after.Mode().IsRegular() || !os.SameFile(before, info) || !os.SameFile(after, info) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	// 活跃日志可能继续追加，仅传输打开时的完整快照，不追逐后续写入。
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, f, info.Size())
}
