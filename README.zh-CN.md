# Download Speedup · 下载加速

[English](./README.md) · **简体中文**

一个自托管的流式 HTTP 中继服务，把跨境下载（GitHub Releases、原始文件、Hugging Face 模型、PyPI / npm 包……）路由到**你自己的服务器**上来，把慢速下载变成快速下载。

把原始 URL 粘到网页里（或者 `POST /api/generate`），服务会返回一个镜像链接，形如：

```
https://your-server.example.com/https://github.com/owner/repo/releases/download/v1/file.tar.gz
```

当有人访问这个链接时，Go 后端会去上游建立连接，根据白名单校验目标域名，然后把响应**直接流式转发**回客户端——支持 `Range` 请求和 HTTP/2，所以续传、`aria2c -x16`、IDM 多线程都开箱即用。

---

## 亮点

- **纯流式代理**——字节从上游直接管道到客户端，不缓存整个文件，没有临时文件。几个 GB 的下载只占用 < 100 MB 内存。
- **续传 / Range** —— `Range`、`If-Range`、`If-Modified-Since` 全部转发；上游的 `206 Partial Content` 原样返回。
- **两种 URL 形式**——路径式 `/<原始URL>`（兼容 ghproxy）和查询式 `/api/proxy?url=...`，后者适用于路径会被外层 CDN 规范化的环境。
- **域名白名单**——默认必须在 `ALLOWED_DOMAINS` 里；子域名按后缀匹配。也可以切到 `open` 模式给内部信任环境用。
- **并发排队，不拒绝**——超出 `MAX_CONCURRENT_PER_IP` / `MAX_CONCURRENT_TOTAL` 的请求会**阻塞排队**，等到有空位再继续，不会返回 429。
- **大小限制**—— `MAX_FILE_SIZE` 在开始流式传输前就把过大的请求挡掉。
- **服务端跟随重定向**——下载工具（IDM / 迅雷 / 浏览器内置下载器）无需处理 30x 跳转，看到的就是最终的 200 响应。
- **加固运行时**——distroless 镜像，非 root 用户，只读文件系统，不带任何 Go 外部依赖（不需要 `go.sum`）。
- **可观测性**—— `GET /api/stats` 返回运行时长、累计字节、活跃流数和最近 50 次下载摘要（**不含具体 URL 路径**，保护下载隐私）。前端每 8 秒轮询一次。
- **一行部署**—— `docker compose up -d` 同时构建并启动所有服务。

---

## 快速开始

```bash
git clone <本仓库>
cd download_speedup

# 复制配置模板并按需修改
cp .env.example .env
$EDITOR .env

docker compose up -d --build
```

浏览器打开 `http://<你的服务器>:8080/`，粘贴一个 URL，点 **Generate**，把生成的链接分享出去即可。

> **默认端口是 8080 / 8443**（不是 80 / 443），这样在已经跑了 nginx/Apache 的服务器上能直接拉起来。如果你这台服务器 80 端口空闲，并希望直接用 80，在 `.env` 里把 `HTTP_PORT=80` 即可。

### 验证服务是否正常

```bash
curl -fsS http://localhost:8080/healthz
# {"status":"ok","layer":"nginx"}

curl -fsS -X POST http://localhost:8080/api/generate \
  -H 'content-type: application/json' \
  -d '{"url":"https://github.com/torvalds/linux/raw/master/README"}'
# {"original_url":"...","accelerated_url":"http://localhost:8080/https://github.com/...","host":"github.com","allowed":true}

curl -L -o README.md \
  "http://localhost:8080/https://github.com/torvalds/linux/raw/master/README"
```

---

## 配置项

所有配置都是环境变量。`.env.example` 里的默认值适合小服务器，繁忙的镜像站建议调大。

| 变量 | 默认值 | 作用 |
|---|---|---|
| `HTTP_PORT` / `HTTPS_PORT` | `8080` / `8443` | nginx 在宿主机绑定的端口。 |
| `PUBLIC_BASE_URL` | *(自动)* | 强制指定生成链接用的协议+主机名（例如 `https://dl.example.com`）。留空时根据请求 Host 头自动推断。 |
| `NGINX_SERVER_NAME` | `_` | nginx 的 `server_name`。有正式域名后请填上。 |
| `DOMAIN_MODE` | `whitelist` | `whitelist` 强制走 `ALLOWED_DOMAINS`；`open` 允许任意域名（仅内部信任环境用）。 |
| `ALLOWED_DOMAINS` | GitHub + HF + PyPI + npm | 逗号分隔的白名单。子域名按后缀匹配。 |
| `MAX_FILE_SIZE` | `10737418240`（10 GiB） | 上游 `Content-Length` 上限。超过即拒绝。 |
| `REQUEST_TIMEOUT_SECONDS` | `3600` | 单次下载最长时长（秒）。 |
| `UPSTREAM_DIAL_TIMEOUT_SECONDS` | `15` | 连接上游的 TCP 超时。 |
| `MAX_CONCURRENT_PER_IP` | `32` | 每个客户端 IP 同时活跃的下载数。超出时**排队等候**，不返回 429。 |
| `MAX_CONCURRENT_TOTAL` | `512` | 全服务器同时活跃的下载数（保护内存）。 |
| `LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error`。 |

### 开启 HTTPS

1. 把 `fullchain.pem` 和 `privkey.pem` 放到 `./nginx/certs/` 目录（用 `certbot certonly --standalone` 最简单）。
2. 编辑 `nginx/conf.d/default.conf`，取消 `443` server 块的注释。
3. 在 `.env` 里设置：
   - `NGINX_SERVER_NAME=your.domain.example`
   - `PUBLIC_BASE_URL=https://your.domain.example`
4. `docker compose up -d`。

证书自动续期可以挂载宿主机的 Let's Encrypt 目录，或者在宿主上跑：

```bash
certbot renew --deploy-hook "docker compose restart nginx"
```

---

## 代理支持的 URL 形式

| 形式 | 示例 | 何时使用 |
|---|---|---|
| 路径式 | `GET /https://github.com/u/r/raw/main/f` | 默认。兼容 ghproxy，配合 `curl -L` / `wget` / `aria2c` 都能直接用。 |
| 查询式 | `GET /api/proxy?url=https%3A%2F%2F…` | 当路径式 URL 会被外层 CDN 规范化时（`//` 被合并），用查询式可规避。 |
| GitHub blob 自动改写 | `https://github.com/u/r/blob/main/f` → `raw.githubusercontent.com/u/r/main/f` | 允许用户直接粘贴 GitHub 网页 URL。 |

其它形式一律 HTTP 400 拒绝。

---

## API 参考

### `POST /api/generate`

校验上游 URL 并返回加速链接。**只校验、不下载**，调用极快。

```http
POST /api/generate
content-type: application/json

{"url":"https://github.com/owner/repo/releases/download/v1/file.zip"}
```

成功响应：

```json
{
  "original_url": "...",
  "accelerated_url": "https://dl.example.com/https://github.com/...",
  "host": "github.com",
  "allowed": true
}
```

被白名单拦截时：

```json
{
  "original_url": "...",
  "host": "...",
  "allowed": false,
  "reason": "host not in allowlist"
}
```

### `GET /api/config`

公开配置：白名单模式、允许的域名列表、文件大小上限、限速设置。前端用它渲染"Allowed sources"标签。

### `GET /api/stats`

```json
{
  "uptime_seconds": 3601,
  "total_requests": 142,
  "success_requests": 138,
  "failed_requests": 4,
  "bytes_transferred": 12884901888,
  "active_downloads": 2,
  "recent": [
    {
      "timestamp": "...",
      "host": "github.com",
      "bytes": 12345678,
      "status": 200,
      "duration_seconds": 12.4
    }
  ]
}
```

> 隐私设计：`recent` 数组**只包含域名**，**不包含完整路径或文件名**，避免通过公开的 `/api/stats` 泄露用户下载历史。完整 URL 仅出现在管理员可见的 docker 日志里，便于排错。

### `GET /healthz`

返回 `{"status":"ok"}`。nginx 层会带 `layer:"nginx"`，后端层会带 `layer:"backend"`。Docker / K8s 探活用。

---

## 架构

```
┌──────────┐    HTTPS/HTTP    ┌──────────┐   HTTP(keepalive)   ┌──────────┐
│ 浏览器   │ ───────────────▶ │  nginx   │ ──────────────────▶ │  Go      │
│  curl    │                  │ (TLS,    │                     │  后端    │
│  aria2c  │ ◀─── 流式传输 ── │ 静态资源)│ ◀── 流式传输 ────── │  (代理)  │
└──────────┘                  └──────────┘                     └────┬─────┘
                                                                    │
                                                                    ▼
                                                              上游主机
                                                              (github.com, …)
```

- **nginx** 终结 TLS、托管静态前端、把其它请求转发给后端；`proxy_buffering off` 保证流式响应原样通过，不会被缓存到磁盘。
- **后端**是一个单文件静态 Go 二进制，跑在 distroless 镜像里，非 root 用户，根文件系统只读，`/tmp` 挂 tmpfs。

### 目录结构

```
download_speedup/
├── docker-compose.yml         # 服务定义、healthcheck、资源限制
├── .env.example               # 配置模板
├── README.md                  # 英文
├── README.zh-CN.md            # 中文（本文档）
├── backend/                   # Go 服务（仅依赖标准库）
│   ├── Dockerfile
│   ├── go.mod
│   ├── main.go                # 启动、信号处理、healthcheck CLI
│   ├── config.go              # 环境变量驱动的配置
│   ├── proxy.go               # 流式代理 + URL 规范化
│   ├── handlers.go            # 路由（health / stats / generate / proxy）
│   ├── middleware.go          # panic 恢复、请求 ID、日志、安全头
│   ├── ratelimit.go           # 并发上限（满了排队）
│   └── stats.go               # 运行计数 + 最近下载历史
├── nginx/
│   ├── Dockerfile
│   ├── conf.d/default.conf    # 边缘配置，TLS-ready
│   └── certs/.gitkeep         # 把 fullchain.pem / privkey.pem 放这里
├── frontend/                  # 纯静态前端（无构建步骤）
│   ├── index.html
│   ├── style.css
│   └── app.js
└── logs/                      # nginx + 后端的日志挂载点
```

---

## 运维注意事项

- **带宽不是免费的**。这个服务的本质是让**你的服务器**为每个字节付出口流量。请把 `MAX_FILE_SIZE`、并发数和限速调成合理值。如果不想完全公开，建议加 basic-auth（nginx）或 Cloudflare Access。
- **前面套了 Cloudflare / CDN？** 免费 CDN 会拒绝大于约 100 MiB 的响应。要么用 Cloudflare Worker，要么给代理路径关掉缓存。查询式接口 `/api/proxy?url=...` 在第三方规范化路径的环境里更稳。
- **更新白名单**：直接改 `.env` + `docker compose up -d` 即可，无需重新构建。
- **日志**：JSON 格式输出到 stdout（被 Docker 捕获）。长期保存建议接 sidecar（Vector / Promtail 等）。

---

## 实战场景

### 一键加速脚本

```bash
#!/bin/bash
# 用法: ./speedup.sh https://github.com/owner/repo/.../file.zip
PROXY="http://你的服务器:8080"
URL="$1"
curl -L -o "$(basename "$URL")" "$PROXY/$URL"
```

### CI/CD 里加速下载

```yaml
- name: Download via mirror
  run: |
    curl -fL -o tool.tgz \
      "http://你的服务器:8080/https://github.com/owner/repo/releases/download/v1/tool.tgz"
```

### 多线程下载

```bash
# aria2c：并发拉取分块，比单连接快
aria2c -x 8 -s 8 -k 16M -o file.zip \
  "http://你的服务器:8080/https://github.com/.../file.zip"
```

由于并发超限会**自动排队**而非拒绝，多线程客户端不需要重试逻辑。

### `pip install` 绕开慢的 PyPI

```bash
pip install -i "http://你的服务器:8080/https://pypi.org/simple/" some-package
```

---

## 开发

```bash
cd backend
go build ./...
DOMAIN_MODE=open LISTEN_ADDR=:8080 ./speedup
# 另开一个终端
curl -L http://localhost:8080/https://raw.githubusercontent.com/torvalds/linux/master/README
```

前端是纯 HTML/CSS/JS，可以直接打开 `frontend/index.html`，也可以用任意静态服务器托管，并通过 nginx 指向运行中的后端。

---

## 许可证

MIT —— 如需添加 `LICENSE` 文件请自行补充。
