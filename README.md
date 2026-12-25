# 个人 WebDAV 服务

单用户 HTTP Basic Auth，使用 golang.org/x/net/webdav，文件直接保存在磁盘。锁在内存中，重启后释放，只运行一个实例。

## 本机启动

使用 Go 1.27.4 或兼容的更新版本。在项目目录首次执行：

```sh
umask 077
cp -n config.example.yaml config.yaml
chmod 600 config.yaml
vi config.yaml
```

将 username 改成自己的用户名（不可为空或含英文冒号），将 password 的 CHANGE_ME 换成密码管理器生成的独立随机密码。至少 16 个字符，包含英文大写、小写、数字、其他字符中的至少三类。建议用 YAML 单引号包住密码，内部单引号写成两个单引号。保存后无需设置环境变量：

```sh
go run ./cmd/webdav
# 在另一终端验证，按提示输入密码，用户名按实际修改
curl -i -u imoney -X PROPFIND -H 'Depth: 1' http://127.0.0.1:8080/
```

预期返回 207。修改配置后重启。不要分享或提交明文配置。

## 配置

同一字段优先使用环境变量，其次为工作目录中的 config.yaml，最后为内置默认值。可用 `DAV_CONFIG=/path/to/config.yaml go run ./cmd/webdav` 指定必须存在的文件。默认文件缺失时可完全使用环境变量。显式设置的空值也会覆盖文件。

| YAML | 环境变量 | 默认值 |
|---|---|---|
| listen | DAV_LISTEN | 127.0.0.1:8080 |
| data | DAV_DATA | ./data |
| timeout | DAV_TIMEOUT | 5m，读写超时，可用 30s、10m 等 |
| username | DAV_USERNAME | 必填 |
| password | DAV_PASSWORD | 必填 |

相对路径基于进程工作目录。请使用专用目录，配置和备份都放在目录外。启动自动递归创建缺失目录，新增目录权限最多 0700，新增文件最多 0600。已有目录不改权限。路径是文件、无法创建或无法写入和删除测试文件时退出。通过 os.Root 限制访问范围，避免在目录内放链接或挂载其他文件系统。大文件同步请相应增加超时。

## Docker Compose

先按上文准备 config.yaml，再执行：

```sh
mkdir -p ./data
export DAV_UID="$(id -u)" DAV_GID="$(id -g)"
docker compose up -d --build
docker compose logs dav
```

使用普通用户操作，确保该用户可读配置、可读写数据目录。预建宿主目录可避免 Docker 以 root 身份创建。后续 Compose 操作也要保留上述 UID/GID。配置只读挂载，容器内强制监听 :8080、存储到 /data，宿主仅发布 127.0.0.1:8080。宿主 ./data 绑定挂载，删除容器后文件保留。更换路径或端口请同步修改 compose.yaml。修改配置后执行 `docker compose up -d --force-recreate`。

## HTTPS 和 iMoney

Basic Auth 凭据随请求发送，公网只用 HTTPS。示例使用同宿主机上的 Caddy，将自己的域名指向主机并开放 80、443，勿对外开放 8080。Caddyfile：

```
dav.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

使用独立域名根路径，保留原始 Host、Destination、Authorization 和 WebDAV 方法。代理日志避免记录敏感头和路径。

在 iMoney 的 WebDAV 设置中填入服务器地址 `https://dav.example.com/`（换成自己的域名）、用户名 imoney（按配置修改）和同一密码。手机上的 127.0.0.1 指手机自身。若使用专用子目录，先通过 WebDAV 客户端创建 imoney 目录，再填 `https://dav.example.com/imoney/`。首次同步前先备份本机账本。

## 备份与恢复

暂停客户端同步并停止服务（本地 Ctrl+C 或 `docker compose stop`），在项目目录执行：

```sh
umask 077
tar -czf "../dav-$(date +%Y%m%d-%H%M%S).tar.gz" data
```

自定义目录请调整路径。将归档加密异地保存，配置单独安全保管。恢复时先解压到空目录，检查内容和属主，保留原数据副本再切换目录，重启并验证下载。

## 验证

```sh
go test -count=1 ./...
go vet ./...
go build ./cmd/webdav
```
