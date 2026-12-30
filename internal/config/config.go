package config

import (
	"errors"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// LogConfig 指定独立日志目录、保留天数和可选的只读监控接口令牌。
type LogConfig struct {
	Dir           string
	RetentionDays int    `yaml:"retention_days"`
	APIToken      string `yaml:"api_token"`
}

// StorageConfig 控制单文件字节上限、磁盘保留空间和上传并发。
type StorageConfig struct {
	MaxFileBytes         int64 `yaml:"max_file_bytes"`
	MinFreeBytes         int64 `yaml:"min_free_bytes"`
	MaxConcurrentUploads int   `yaml:"max_concurrent_uploads"`
}

// Config 保存启动时生效的服务配置。
type Config struct {
	Storage        StorageConfig
	Log            LogConfig
	Listen         string
	HTTPSListen    string `yaml:"https_listen"`
	TLSCert        string `yaml:"tls_cert"`
	TLSKey         string `yaml:"tls_key"`
	Data           string
	Username       string
	Timeout        time.Duration
	Password       string
	TrustedProxies []netip.Prefix `yaml:"trusted_proxies"`
}

// Load 按默认值、配置文件、环境变量的顺序加载并检查参数。
func Load() (Config, error) {
	c := Config{Log: LogConfig{Dir: "./logs", RetentionDays: 30}, Listen: "127.0.0.1:18080", Data: "./data", Timeout: 5 * time.Minute}
	c.Storage = StorageConfig{MaxFileBytes: 512 << 20, MinFreeBytes: 1 << 30, MaxConcurrentUploads: 3}
	file, explicit := os.LookupEnv("DAV_CONFIG")
	if !explicit {
		file = "config.yaml"
	}
	f, err := os.Open(file)
	if err == nil {
		defer f.Close()
		dec := yaml.NewDecoder(f)
		dec.KnownFields(true)
		if dec.Decode(&c) != nil {
			return c, errors.New("YAML 配置格式或字段有误")
		}
	} else if explicit || !os.IsNotExist(err) {
		return c, err
	}
	for key, dst := range map[string]*string{
		"DAV_LISTEN": &c.Listen, "DAV_HTTPS_LISTEN": &c.HTTPSListen,
		"DAV_TLS_CERT": &c.TLSCert, "DAV_TLS_KEY": &c.TLSKey,
		"DAV_LOG_DIR": &c.Log.Dir, "DAV_LOG_API_TOKEN": &c.Log.APIToken,
		"DAV_DATA": &c.Data, "DAV_USERNAME": &c.Username, "DAV_PASSWORD": &c.Password,
	} {
		if v, ok := os.LookupEnv(key); ok {
			*dst = v
		}
	}
	if err := c.Storage.loadLimits(); err != nil {
		return c, err
	}
	if v, ok := os.LookupEnv("DAV_LOG_RETENTION_DAYS"); ok {
		c.Log.RetentionDays, err = strconv.Atoi(v)
		if err != nil {
			return c, errors.New("DAV_LOG_RETENTION_DAYS 必须为整数")
		}
	}
	if strings.TrimSpace(c.Log.Dir) == "" || c.Log.RetentionDays < 1 || c.Log.RetentionDays > 30 {
		return c, errors.New("日志目录不能为空，保留天数必须在 1 到 30 之间")
	}
	if token := c.Log.APIToken; token != "" {
		// 令牌独立于 WebDAV 凭据，仅允许至少 32 字节的可打印 ASCII 字符。
		if len(token) < 32 || token == c.Password || token == c.Username+":"+c.Password || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
			return c, errors.New("日志 API 令牌须为独立的至少 32 字节无空白 ASCII 字符串")
		}
	}
	if v, ok := os.LookupEnv("DAV_TIMEOUT"); ok {
		c.Timeout, err = time.ParseDuration(v)
		if err != nil {
			return c, errors.New("DAV_TIMEOUT 格式错误")
		}
	}
	if strings.TrimSpace(c.Username) == "" || strings.Contains(c.Username, ":") || !strong(c.Password) {
		return c, errors.New("请设置不含冒号的用户名和至少 12 位且含三类字符的密码")
	}
	if c.Listen == "" && c.HTTPSListen == "" {
		return c, errors.New("至少启用一个 HTTP 或 HTTPS 监听地址")
	}
	if c.Listen == c.HTTPSListen {
		return c, errors.New("HTTP 和 HTTPS 监听地址冲突")
	}
	if c.HTTPSListen != "" {
		if strings.TrimSpace(c.TLSCert) == "" || strings.TrimSpace(c.TLSKey) == "" {
			return c, errors.New("启用 HTTPS 需要同时提供 tls_cert 和 tls_key")
		}
	} else if c.TLSCert != "" || c.TLSKey != "" {
		return c, errors.New("配置证书时必须指定 https_listen")
	}
	if strings.TrimSpace(c.Data) == "" || c.Timeout <= 0 {
		return c, errors.New("监听地址、数据目录或超时无效")
	}
	return c, nil
}

// strong 拒绝示例密码和字符种类过少的短口令。
func strong(p string) bool {
	p = strings.TrimSpace(p)
	if len([]rune(p)) < 12 || p == "CHANGE_ME" {
		return false
	}
	classes := map[int]bool{}
	for _, r := range p {
		switch {
		case r >= 'a' && r <= 'z':
			classes[1] = true
		case r >= 'A' && r <= 'Z':
			classes[2] = true
		case r >= '0' && r <= '9':
			classes[3] = true
		default:
			classes[4] = true
		}
	}
	return len(classes) >= 3
}

// loadLimits 校验最终生效的上传限制，避免零值或数值溢出关闭保护。
func (s *StorageConfig) loadLimits() error {
	for key, dst := range map[string]*int64{"DAV_MAX_FILE_BYTES": &s.MaxFileBytes, "DAV_MIN_FREE_BYTES": &s.MinFreeBytes} {
		if raw, ok := os.LookupEnv(key); ok {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return errors.New(key + " 必须为整数字节数")
			}
			*dst = n
		}
		if *dst < 1 || *dst > 1<<60 {
			return errors.New(key + " 必须在 1 到 2^60 字节之间")
		}
	}
	if raw, ok := os.LookupEnv("DAV_MAX_CONCURRENT_UPLOADS"); ok {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return errors.New("DAV_MAX_CONCURRENT_UPLOADS 必须为整数")
		}
		s.MaxConcurrentUploads = n
	}
	if s.MaxConcurrentUploads < 1 || s.MaxConcurrentUploads > 1024 {
		return errors.New("并发上传限制须在 1 到 1024 之间")
	}
	return nil
}
