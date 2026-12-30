# WebDAV Server

[English](README.md) | 简体中文

一个使用 Go 编写的轻量、自托管 WebDAV 服务，适用于通用文件管理、文件同步和备份。基于 `golang.org/x/net/webdav` 实现，兼容支持标准 WebDAV 的客户端，无需数据库。

当前版本：**v1.2.1**

## 特性

- 单用户 HTTP Basic Auth 认证及登录失败限流。
- 本地磁盘存储，自动创建数据目录，无需外部数据库。
- PUT 原子上传，避免上传中断破坏已有文件。
- 支持原生 HTTP、HTTPS 及反向代理部署。
- YAML 配置与环境变量覆盖，支持 Docker Compose。
- 访问日志、中文上传结果日志及按日轮转，默认保留 30 天。

本项目面向单用户、单实例部署。文件锁保存在内存中，服务重启后释放；不提供多用户隔离或文件历史版本。

## 版本记录

- **v1.2.1** 新增按天轮转的文件日志，默认保留 30 天，控制台继续输出。
- **v1.2** 支持 PUT 原子写入、按 IP 限制认证失败次数、访问日志及中文文件写入成功和失败日志。
- **v1.1** 支持原生 HTTPS，可单独启动 HTTP、HTTPS 或同时监听两个端口。
- **v1.0** 提供单用户 WebDAV 文件管理、本地磁盘存储和 YAML 配置。

从 v1.1 升级可沿用原配置。使用反向代理时，请先核对下方的 `trusted_proxies` 设置，避免多个客户端共用代理 IP 的失败计数。排查文件上传时可搜索“文件写入成功”或“文件写入失败”，按文件路径和时间核对上传结果。

## 本机启动

使用 Go 1.27.4 或兼容的更新版本。在项目目录首次执行：

```sh
umask 077
cp -n config.example.yaml config.yaml
chmod 600 config.yaml
vi config.yaml
```

将 `username` 改成自己的用户名（例如 `webdav`，不可为空或含英文冒号），将 `password` 的示例值换成密码管理器生成的独立随机密码。建议至少 16 个字符（程序要求至少 12 个），包含英文大写、小写、数字、其他字符中的至少三类。建议用 YAML 单引号包住密码，内部单引号写成两个单引号。保存后无需设置环境变量：

```sh
go run ./cmd/webdav
# 在另一终端验证，按提示输入密码，用户名按实际修改
curl -i -u webdav -X PROPFIND -H 'Depth: 1' http://127.0.0.1:18080/
```

预期返回 207。修改配置后重启。不要分享或提交明文配置。

## 配置

同一字段优先使用环境变量，其次为工作目录中的 config.yaml，最后为内置默认值。可用 `DAV_CONFIG=/path/to/config.yaml go run ./cmd/webdav` 指定必须存在的文件。默认文件缺失时可完全使用环境变量。显式设置的空值也会覆盖文件。

| YAML | 环境变量 | 默认值 |
|---|---|---|
| listen | DAV_LISTEN | 127.0.0.1:18080，空字符串关闭 HTTP |
| https_listen | DAV_HTTPS_LISTEN | 空，关闭 HTTPS |
| tls_cert | DAV_TLS_CERT | 空，PEM 证书链文件 |
| tls_key | DAV_TLS_KEY | 空，匹配的 PEM 私钥文件 |
| data | DAV_DATA | ./data |
| storage.max_file_bytes | DAV_MAX_FILE_BYTES | 536870912 (512 MiB) |
| storage.min_free_bytes | DAV_MIN_FREE_BYTES | 1073741824 (1 GiB) |
| storage.max_concurrent_uploads | DAV_MAX_CONCURRENT_UPLOADS | 3 |
| log.dir | DAV_LOG_DIR | ./logs |
| log.retention_days | DAV_LOG_RETENTION_DAYS | 30，允许 1 至 30 |
| log.api_token | DAV_LOG_API_TOKEN | 空，关闭只读监控接口 |
| timeout | DAV_TIMEOUT | 5m，读写超时，可用 30s、10m 等 |
| username | DAV_USERNAME | 必填 |
| password | DAV_PASSWORD | 必填 |
| trusted_proxies | 无（仅 YAML） | []，不信任任何转发头 |

相对路径基于进程工作目录。请使用专用目录，配置、证书、日志和备份归档都放在数据目录外。启动自动递归创建缺失目录，新增目录权限最多 0700，新增文件最多 0600。已有目录不改权限。路径是文件、无法创建或无法写入和删除测试文件时退出。通过 os.Root 限制访问范围，避免在目录内放链接或挂载其他文件系统。大文件同步请相应增加超时。

## 写入保护与兼容性

旧配置自动使用上述默认值。容量按整数字节配置，范围为 1 至 2^60，并发数为 1 至 1024。环境变量覆盖同名设置，Compose 部署时请把覆盖项传入容器。

- HTTP 和 HTTPS 共用 PUT、COPY 名额。并发已满返回 429 和 Retry-After。已知上传长度时提前检查，分块上传和复制按实际写入量再次检查。单个文件超过限额返回 413。目录复制逐文件计量，整个目录仍受空间预留限制。
- 空间不足或无法读取容量时返回 507。Linux 和 macOS 使用数据所在文件系统的可用字节数。其他平台缺少容量查询实现时会拒绝 PUT 和 COPY。空间检查无法阻止其他进程同时占用磁盘。
- PUT 和 COPY 完成后通过同一文件系统内的重命名发布。MOVE 直接重命名。允许覆盖的普通文件在提交前保留旧目标。目录支持复制或移动到新位置，COPY 支持 Depth 0 和 infinity。覆盖已有目录或跨类型替换返回 409，禁止覆盖的请求遇到已有目标返回 412。COPY 与 MOVE 需要独占目录变更权限，同时进行的其他写操作可能收到 423，可稍后重试。客户端必须遵守 WebDAV 锁。
- 请使用单进程专用数据目录，避免其他程序同时修改。禁止符号链接、上级目录跳转、根目录复制或移动，以及源目标互相包含。临时文件及目录使用保留前缀 `.webdav-put-`。异常断电后可在停服并核实内容后清理残留项。
- WebDAV 成功和错误响应均设置 `Cache-Control: no-store, private` 和 `X-Content-Type-Options: nosniff`。反向代理应保留这些响应头。

## 日志轮转

旧配置自动使用以下默认值。升级前请确认服务账号可创建或写入日志目录。日志目录须专用，不能位于 WebDAV 数据目录内。

```yaml
log:
  dir: "./logs"
  retention_days: 30
  api_token: ""
```

服务按进程本地日期写入 `logs/webdav-YYYY-MM-DD.log`（默认容器按 UTC），同日重启追加。访问记录和上传结果共用该文件，同时输出到标准错误。启动及每天午夜清理，空闲时也执行。保留今天和之前 29 个自然日，停机期间到期的日志在下次启动时清理。仅清理目录第一层日期有效且符合上述文件名的普通文件，不处理子目录和符号链接。不要在此目录存放同名的其他文件。

新日志目录权限最多 0750，新日志文件最多 0640，实际权限受进程 umask 影响。已有权限不变，仅向可信的日志读取组授予访问权限。日志目录不可用时启动失败，运行中写入或清理异常会在控制台提示。应用的保留期只适用于自己的日志文件，Docker 和系统收集的控制台副本需单独设置保留策略。

## 可选的只读日志 API

默认关闭。在受保护的配置文件中设置 `log.api_token`（或服务环境变量 `DAV_LOG_API_TOKEN`）即可启用。令牌必须独立于 WebDAV 凭据，至少 32 个无空白可打印 ASCII 字符，建议使用 `openssl rand -hex 32` 生成 32 随机字节。重启生效。令牌仅存放在服务端的受保护配置或采集侧密钥存储中，不要放入公开网页、浏览器 JavaScript、URL、仓库或日志。

| 请求 | 返回 |
|---|---|
| `GET /__logs` | 可用日期 JSON 数组，按日期倒序（例如 `["2026-12-30","2026-12-29"]`） |
| `GET /__logs/YYYY-MM-DD` | 完整原始日志快照，`text/plain; charset=utf-8` |

两个接口均使用请求头 `Authorization: Bearer <token>`。仅支持 GET；缺少或错误令牌返回 401，多次失败可能返回 429，其他方法返回 405，日期非法、不存在或超出保留期返回 404。仅允许 HTTPS（否则返回 403），支持直接 TLS 或已配置的可信反向代理；该代理必须覆盖 `X-Forwarded-Proto` 为外部请求的实际协议。建议代理到源站也使用加密连接；不要在公网明文 HTTP 传输令牌。接口不接受 WebDAV Basic Auth，不能访问备份文件，拒绝符号链接，并返回 `Cache-Control: no-store, private`。反向代理/CDN 不得覆盖禁止缓存的策略。日志目录只能由可信服务管理者写入。日志可能包含文件路径及 IP，务必限制令牌访问权限。

启用后，根目录的 `/__logs`、`/__status`、`/__metrics` 及其子路径由监控保留。WebDAV 请求路径和 Destination 经 URL 解码及规范化后按大小写不敏感的规则检查。启动时如有冲突，控制台会告警，原有资源保留在磁盘并从 WebDAV 和状态清单隐藏。停服后迁移同名资源，或关闭监控后重新访问。接口只列出和读取日志轮转使用的独立根目录中日期有效、在保留范围内的普通 `webdav-YYYY-MM-DD.log` 文件。当日日志按打开时的完整快照返回，后续追加将在下次请求可见，不提供写入/删除接口。

调用示例（替换实际域名，从受保护的存储读取或无回显输入令牌）：

```sh
read -r -s LOG_API_TOKEN
printf 'Authorization: Bearer %s\n' "$LOG_API_TOKEN" | curl -fsS --header @- https://dav.example.com/__logs
printf 'Authorization: Bearer %s\n' "$LOG_API_TOKEN" | curl -fsS --header @- https://dav.example.com/__logs/2026-12-30
unset LOG_API_TOKEN
```

## 可选的只读状态 API

`GET /__status` 沿用日志 API 的 `log.api_token`、HTTPS、Bearer 鉴权、共享失败限流与禁止缓存策略，无需新令牌或配置。调用示例：

```sh
printf 'Authorization: Bearer %s\n' "$LOG_API_TOKEN" | curl -fsS --header @- https://dav.example.com/__status
```

返回 JSON 字段：

| 字段 | 含义 |
|---|---|
| `status`、`started_at`、`uptime_seconds` | `running`、服务启动时间（UTC）、HTTP 服务运行秒数 |
| `listeners` | 已实际绑定的端口数组，例如 `{ "protocol": "https", "port": 8443 }`，不返回内部地址 |
| `version`、`commit` | 编译版本或 Git 提交号，可用时返回，否则省略 |
| `files` | WebDAV 数据根目录递归文件和目录清单，例如 `{ "path": "backups/example.zip", "size_bytes": 1234, "modified_at": "2026-12-30T12:00:00Z", "is_dir": false }` |
| `file_count`、`total_size_bytes` | 普通文件数及大小之和，不含目录 |
| `latest_file_modified_at` | 最近文件修改时间，没有文件时为 `null` |
| `latest_backup_at`、`latest_sync_at` | 分别为 `backups/`（不含 `backups/sync/`）及 `backups/sync/` 下最近文件修改时间，无对应文件为 `null` |
| `disk` | Linux/macOS 上数据目录所在文件系统的 `{ "total_bytes": ..., "available_bytes": ... }`，查询失败或平台不支持时为 `null` |

路径均相对于配置的数据根目录，目录大小为 0。遍历跳过符号链接、特殊文件及未提交的上传临时文件，不读取备份内容、不返回配置、凭据、证书或绝对服务器路径。最近时间从文件 mtime 推导，不代表同步成功的证明。并发变更期间不保证事务级快照一致性。扫描失败、超过 100,000 个条目或 10 秒扫描预算时返回 503。数据目录须专用于 WebDAV 文件。文件名属于隐私信息，请保护令牌，仅在服务端获取状态。

## 可选的只读服务器指标 API

`GET /__metrics` 沿用监控 API 的令牌、HTTPS 校验、失败限流和禁止缓存响应头，无需新增端口或凭据。Linux 指标只读取固定 `/proc` 文件，不执行系统命令，不读取进程命令行或环境变量。返回 JSON 字段：

| 字段 | 含义 |
|---|---|
| `cpu_usage_percent` | `/proc/stat` 两次间隔 200ms 采样差值计算的整体 CPU 繁忙百分比；idle/iowait 算空闲，不重复累计 guest 时间 |
| `memory` | `{ "total_bytes", "used_bytes", "available_bytes" }`，来自 MemTotal 和 MemAvailable；已用等于总量减可用 |
| `disk` | 数据目录所在文件系统 `{ "total_bytes", "used_bytes", "available_bytes" }`（Linux/macOS），来自 statfs；已用不含空闲块，可用不含保留块 |
| `system_uptime_seconds` | 操作系统运行时长整秒，并非 WebDAV 进程运行时长 |
| `load_average` | `{ "one", "five", "fifteen" }`：1、5、15 分钟负载 |
| `processes` | `{ "webdav", "keepalive_mem", "xray", "x_ui" }`：固定进程存在性；WebDAV 能响应为 true，其余匹配可见的 proc comm 名称 |
| `network` | `{ "rx_bytes", "tx_bytes" }`：非回环接口累计收发量；桥接等情况可能重复计数 |

不可用指标返回 `null`（非 Linux 平台的 proc 指标不可用）。进程存在性并非 systemd 健康检查：false 表示未找到匹配的可见进程名，不保证服务已停止；访问受限时可能为 null。容器或命名空间会限制可见范围。不返回进程 ID、命令行、环境变量、路径、备份内容、配置或凭据。令牌仅在服务端使用。访问日志标记 `endpoint=metrics`。

## 服务结构

HTTP 入口使用 Go 标准库 `net/http`，采用简单的独立路由表，不依赖第三方 Web 框架：

```text
internal/
  config/      # 配置加载
  server/      # 启动、监听、优雅关闭、日志轮转
  router/      # 统一注册和分发路由
  middleware/  # Basic/Bearer 鉴权、限流、访问及上传日志
  handler/     # WebDAV、日志、状态、指标接口处理
  storage/     # 文件操作及元数据
  metrics/     # 系统只读指标采集
```

`http.Server` 调用 `router.Router.ServeHTTP`，监控路径只匹配一次，进入已注册的中间件链与具体处理器。其他路径原样交给 WebDAV 中间件链和 `webdav.Handler`。显式路由避免标准 `http.ServeMux` 自动清理路径或重定向影响 WebDAV。监控凭据与 WebDAV 凭据独立，访问日志统一记录。

## 访问日志、登录保护和上传

每个请求结束后向标准错误输出一条访问日志。直接运行可在终端查看，Compose 使用 `docker compose logs -f dav`。记录时间、客户端 IP、协议、方法、状态码、响应体字节数和耗时，不记录文件名、路径、查询参数、账号、认证头和正文。日志含 IP，请限制读取权限。只读监控请求（含鉴权失败）也会写入同一个当日日志文件，追加固定标识 `endpoint=log_list`、`endpoint=log_read`、`endpoint=status` 或 `endpoint=metrics`，不记录实际 URL 路径、令牌或请求正文。日志读取请求本身会在响应结束后记入文件，下次读取可见。

```text
access ip=192.0.2.8 scheme=https method="PUT" status=201 response_bytes=7 duration_ms=32
access ip=192.0.2.8 scheme=https method="GET" status=200 response_bytes=512 duration_ms=2 endpoint=status
```

所有通过认证的 WebDAV 操作共用一种中文操作日志格式，记录客户端 IP、方法、脱敏路径、状态码、响应大小和操作耗时。COPY/MOVE 额外记录目标路径；PUT 额外记录真实写入大小，只有临时文件同步、关闭并原子替换成功后才记录成功，失败时显示已写入量及脱敏原因。207 多状态响应只标记“完成”，不代表每个资源均成功。大小按 1024 进位。未通过认证或触发认证限流的请求仅记访问日志。操作日志含路径及文件名，请限制访问；不记录正文、密码、锁令牌或查询参数。

```text
2026/12/27 12:03:14 [INFO] 文件写入成功
  客户端IP: 192.0.2.8
  请求方法: "PUT"
  文件路径: /documents/report.pdf
  文件大小: 2.35 MB
  状态码: 201
  响应大小: 7 B
  操作耗时: 320ms

2026/12/27 12:04:10 [INFO] 文件移动成功
  客户端IP: 192.0.2.8
  请求方法: "MOVE"
  文件路径: /documents/report.pdf
  目标路径: /documents/archive.pdf
  状态码: 201
  响应大小: 7 B
  操作耗时: 2ms
```

同一 IP 自首次失败起 5 分钟内累计 5 次错误凭据，随后封禁 10 分钟，返回 429 和 Retry-After 秒数。封禁前登录成功会清零。未提供凭据的正常 401 握手不累计。HTTP 和 HTTPS 共用记录，最多保留 4096 个来源，满时淘汰一条记录，重启后清空。

默认 `trusted_proxies: []` 使用直连 IP，忽略转发头。经过代理时，多个客户端可能共用同一个限流计数。仅当代理正确追加或重写 X-Forwarded-For 时，在 YAML 中填入实际可信代理的 CIDR。服务从右至左回溯到第一个不受信任的地址。同机反代可用 `trusted_proxies: ["127.0.0.1/32", "::1/128"]`。使用 Cloudflare 时按实际链路维护其官方 IPv4、IPv6 网段和中间代理地址，切勿信任所有来源。不要将普通客户端所在网段列入可信代理。

PUT 先写入数据根目录的临时文件，完整接收并同步成功后原子重命名。中断时丢弃临时文件，已有文件保持原样。合法空文件仍可上传。请预留足够的空间并让数据目录位于同一文件系统。内部文件名前缀 `.webdav-put-` 被保留，强制断电可能留下隐藏临时文件，停服核对后再清理。写入保护不保留历史版本。

## 原生 HTTP 与 HTTPS

旧配置继续使用 HTTP。Basic Auth 的 HTTP 请求只适合本机或可信内网，公网请只开放 HTTPS。以下片段替换配置中对应的四项，保留自己的账号、数据目录和超时。

```yaml
listen: "127.0.0.1:18080"
https_listen: "127.0.0.1:18443"
tls_cert: "/etc/webdav/tls/fullchain.pem"
tls_key: "/etc/webdav/tls/privkey.pem"
```

- 双监听按上例配置。两端共享文件、认证和锁，HTTP 不自动重定向。
- 仅 HTTPS 时显式写 `listen: ""`，省略该字段会启用默认 HTTP。仅 HTTP 时删除或清空三个 HTTPS 字段。
- 上例只允许本机访问。公网直连时将 https_listen 改为 `":18443"` 或指定网卡地址，选独立的空闲端口，客户端使用 `https://dav.example.com:18443/`。请先确认端口未被其他服务占用。
- 使用客户端信任且匹配域名的证书，证书文件按服务器证书、中间证书顺序排列。私钥须匹配且无需交互解密，仅允许服务账号读取。将配置、证书和私钥放在数据目录之外，真实证书与私钥也要放在仓库外。
- TLS 最低版本为 1.2。证书更新后重启。文件不可读、密钥不匹配、服务器证书过期或端口冲突时整体启动失败。收到 SIGINT 或 SIGTERM 时停止接收请求，最多等待 10 秒后强制关闭剩余连接。

## Docker Compose

先按上文准备 config.yaml，再执行：

```sh
mkdir -p ./data ./logs
chmod 700 ./logs
export DAV_UID="$(id -u)" DAV_GID="$(id -g)"
docker compose up -d --build
docker compose logs dav
```

使用普通用户操作，确保该用户可读配置、可读写数据和日志目录。预建宿主目录可避免 Docker 以 root 身份创建。后续 Compose 操作也要保留上述 UID/GID。配置只读挂载，容器内强制监听 :8080、存储到 /data，宿主仅发布 127.0.0.1:8080。宿主 ./data 和 ./logs 分别绑定到 /data 和 /logs，删除容器后文件保留。更换路径或端口请同步修改 compose.yaml。修改配置后执行 `docker compose up -d --force-recreate`。

直连 HTTPS 时，在 compose.yaml 中取消 HTTPS 端口、三个 HTTPS 环境变量及证书目录只读挂载的注释。将宿主机的 /etc/webdav/tls 换成实际目录，确保容器 UID 能读到证书和私钥，符号链接目标也需在挂载范围内。仅用 HTTPS 时还要将 Compose 的 DAV_LISTEN 改为 "" 并移除 HTTP 映射。默认 Compose 保留本机 HTTP，镜像无需内置证书。

## HTTPS 反向代理

Basic Auth 凭据随请求发送，公网只用 HTTPS。以下示例使用默认 Compose 和同宿主机上的 Caddy（直接运行 Go 时上游端口改为 18080），将自己的域名指向主机并开放 80、443，勿对外开放 8080。Caddyfile：

```
dav.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

使用独立域名根路径，保留原始 Host、Destination、Authorization 和 WebDAV 方法。代理日志避免记录敏感头和路径。

## 客户端连接

在任意支持标准 WebDAV 的客户端（文件管理器、同步工具、备份应用等）中填写：

- 服务器地址：`https://dav.example.com/`（替换为实际域名或 HTTPS 地址）
- 用户名及密码：与服务配置相同
- 协议：WebDAV over HTTPS（公网）

手机或其他设备上的 `127.0.0.1` 指客户端自身，并非服务器。需要使用专用子目录时，先通过 WebDAV 客户端创建目录（例如 `documents`），再连接 `https://dav.example.com/documents/`。首次配置同步前，请备份客户端已有数据，并确认同步方向及删除策略。

例如，可通过 curl 验证连接（根据实际配置修改用户名和地址，按提示输入密码）：

```sh
curl -i -u webdav -X PROPFIND -H 'Depth: 1' https://dav.example.com/
```

预期返回 HTTP 207。

## 备份与恢复

暂停客户端同步并停止服务（本地 Ctrl+C 或 `docker compose stop`），在项目目录执行：

```sh
umask 077
tar -czf "../dav-$(date +%Y%m%d-%H%M%S).tar.gz" data
```

自定义目录请调整路径。将归档加密异地保存，配置单独安全保管。恢复时先解压到空目录，检查内容和属主，保留原数据副本再切换目录，重启并验证下载。

## 测试与构建

```sh
go test -count=1 ./...
go vet ./...
go build ./cmd/webdav
```
