package middleware

import (
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"
	"webdav-server/internal/storage"
)

// Upload 在已认证的 WebDAV PUT 请求上跟踪原子上传结果，并记录脱敏结果日志。
func (s *Chain) Upload(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := s.requestMetadata(r)
		start, ip := info.start, info.ip
		if r.Method == http.MethodPut {
			var result *storage.UploadResult
			r, result = storage.TrackUpload(r)
			// 通过认证后才记录 WebDAV 路径，使用引号转义控制字符并排除查询串。
			defer func() {
				elapsed := time.Since(start).Milliseconds()
				quoted := strconv.Quote(r.URL.Path)
				path := quoted[1 : len(quoted)-1]
				size := fileSize(result.Written)
				if result.Committed {
					log.Printf(`[INFO] 文件写入成功
  客户端IP: %s
  文件路径: %s
  文件大小: %s
  写入耗时: %dms`, ip, path, size, elapsed)
					return
				}
				reason := result.Reason
				if reason == "" {
					switch statusCode(w) {
					case http.StatusRequestEntityTooLarge:
						reason = "文件超过单文件大小限制"
					case http.StatusInsufficientStorage:
						reason = "磁盘可用空间不足或无法查询"
					case http.StatusTooManyRequests:
						reason = "并发上传已达上限"
					default:
						reason = http.StatusText(statusCode(w))
					}
				}
				if reason == "" {
					reason = "请求未完成"
				}
				log.Printf(`[ERROR] 文件写入失败
  客户端IP: %s
  文件路径: %s
  已写入大小: %s
  写入耗时: %dms
  状态码: %d
  失败原因: %s`, ip, path, size, elapsed, statusCode(w), reason)
			}()
		}
		next.ServeHTTP(w, r)
	})
}

// statusCode 读取访问日志包装的最终 HTTP 状态码。
func statusCode(w http.ResponseWriter) int {
	if tracked, ok := w.(*response); ok {
		return tracked.status
	}
	return 0
}

// fileSize 按 1024 进位显示上传大小，字节保留整数。
func fileSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	size := float64(n)
	unit := "B"
	for _, u := range []string{"KB", "MB", "GB", "TB", "PB", "EB"} {
		if size < 1024 {
			break
		}
		size /= 1024
		unit = u
	}
	return fmt.Sprintf("%.2f %s", size, unit)
}
