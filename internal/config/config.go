package config

import (
	"errors"
	"os"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Config 保存启动时生效的服务配置。
type Config struct {
	Listen   string
	Data     string
	Username string
	Timeout  time.Duration
	Password string
}

// Load 按默认值、配置文件、环境变量的顺序加载并检查参数。
func Load() (Config, error) {
	c := Config{Listen: "127.0.0.1:18080", Data: "./data", Timeout: 5 * time.Minute}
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
	for key, dst := range map[string]*string{"DAV_LISTEN": &c.Listen, "DAV_DATA": &c.Data, "DAV_USERNAME": &c.Username, "DAV_PASSWORD": &c.Password} {
		if v, ok := os.LookupEnv(key); ok {
			*dst = v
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
	if strings.TrimSpace(c.Listen) == "" || strings.TrimSpace(c.Data) == "" || c.Timeout <= 0 {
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
