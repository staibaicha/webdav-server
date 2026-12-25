package main

import (
	"log"

	"webdav-server/internal/config"
	"webdav-server/internal/server"
)

// main 加载配置并报告服务启动或运行错误。
func main() {
	c, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	if err := server.Run(c); err != nil {
		log.Fatal(err)
	}
}
