package middleware

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"webdav-server/internal/storage"
)

// WebDAVOperations 统一记录已认证的 WebDAV 请求，仅 PUT 额外跟踪真实原子写入结果。
func (s *Chain) WebDAVOperations(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := s.requestMetadata(r)
		var result *storage.UploadResult
		if r.Method == http.MethodPut {
			r, result = storage.TrackUpload(r)
		}
		defer logOperation(w, r, info, result)
		next.ServeHTTP(w, r)
	})
}

// operationName 将已知的 WebDAV/HTTP 方法映射为中文操作名，未知方法使用固定名称。
func operationName(method string) string {
	switch method {
	case "PUT":
		return "文件写入"
	case "GET":
		return "文件下载"
	case "HEAD":
		return "查询文件信息"
	case "PROPFIND":
		return "查询资源属性"
	case "PROPPATCH":
		return "修改资源属性"
	case "COPY":
		return "文件复制"
	case "MOVE":
		return "文件移动"
	case "DELETE":
		return "文件删除"
	case "MKCOL":
		return "创建目录"
	case "LOCK":
		return "资源加锁"
	case "UNLOCK":
		return "资源解锁"
	case "OPTIONS":
		return "查询服务能力"
	case "POST":
		return "提交请求"
	default:
		return "WebDAV 操作"
	}
}

// logPath 仅记录解码后的路径，转义控制字符并限制异常长输入，不包含查询参数。
func logPath(path string) string {
	const maxPathBytes = 4096
	if len(path) > maxPathBytes {
		end := maxPathBytes
		for end > 0 && !utf8.RuneStart(path[end]) {
			end--
		}
		path = path[:end] + "…"
	}
	quoted := strconv.Quote(path)
	return quoted[1 : len(quoted)-1]
}

// destinationPath 从 COPY/MOVE 的规范 URL 中只提取路径，丢弃主机、用户信息、查询和片段。
func destinationPath(r *http.Request) string {
	if len(r.Header.Values("Destination")) != 1 {
		return "(无有效目标路径)"
	}
	u, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || !strings.HasPrefix(u.Path, "/") {
		return "(无有效目标路径)"
	}
	return logPath(u.Path)
}

// logOperation 统一写入所有操作的日志，PUT 必须以实际提交结果为准，207 仅表示多状态响应完成。
func logOperation(w http.ResponseWriter, r *http.Request, info requestInfo, result *storage.UploadResult) {
	code := statusCode(w)
	if code == 0 {
		code = http.StatusOK
	}
	bytes := 0
	if tracked, ok := w.(*response); ok {
		bytes = tracked.bytes
	}
	level, outcome := "INFO", "完成"
	switch {
	case code >= 400:
		level, outcome = "ERROR", "失败"
	case code >= 200 && code < 300 && code != http.StatusMultiStatus:
		outcome = "成功"
	}
	extra := ""
	if r.Method == "COPY" || r.Method == "MOVE" {
		extra = fmt.Sprintf("\n  目标路径: %s", destinationPath(r))
	}
	if result != nil {
		if result.Committed {
			level, outcome = "INFO", "成功"
			extra = fmt.Sprintf("\n  文件大小: %s", fileSize(result.Written))
		} else {
			level, outcome = "ERROR", "失败"
			extra = fmt.Sprintf("\n  已写入大小: %s\n  失败原因: %s", fileSize(result.Written), uploadFailureReason(result, code))
		}
	}
	log.Printf(`[%s] %s%s
  客户端IP: %s
  请求方法: %.24q
  文件路径: %s%s
  状态码: %d
  响应大小: %s
  操作耗时: %dms`, level, operationName(r.Method), outcome, info.ip, r.Method, logPath(r.URL.Path), extra, code, fileSize(int64(bytes)), time.Since(info.start).Milliseconds())
}

// uploadFailureReason 保留存储层的脱敏失败原因，并统一映射资源限制错误。
func uploadFailureReason(result *storage.UploadResult, code int) string {
	if result.Reason != "" {
		return result.Reason
	}
	switch code {
	case http.StatusRequestEntityTooLarge:
		return "文件超过单文件大小限制"
	case http.StatusInsufficientStorage:
		return "磁盘可用空间不足或无法查询"
	case http.StatusTooManyRequests:
		return "并发上传已达上限"
	}
	if code >= 400 && http.StatusText(code) != "" {
		return http.StatusText(code)
	}
	return "请求未完成"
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
