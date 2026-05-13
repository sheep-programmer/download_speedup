# Download Speedup

**English** · [简体中文](./README.zh-CN.md)

A self-hosted, streaming HTTP relay that turns slow cross-border downloads
(GitHub releases, raw files, Hugging Face models, PyPI/npm tarballs, …) into
fast ones by routing the bytes through *your* server.

Paste an original URL into the web UI (or `POST /api/generate`) and the
service hands back a mirror link of the form:

```
https://your-server.example.com/https://github.com/owner/repo/releases/download/v1/file.tar.gz
```

When someone fetches that link, the Go backend opens an upstream connection,
validates the host against an allowlist, and streams the response straight
through — `Range` requests and HTTP/2 included, so resumable downloads and
parallel chunked clients (`aria2c -x16`, IDM, etc.) work out of the box.

---

## Highlights

- **Stream-only proxy** — bytes are piped directly from upstream to client; no
  full-file buffering, no temp files. Multi-GB downloads use < 100 MB of RAM.
- **Range / resume** — `Range`, `If-Range`, and `If-Modified-Since` are
  forwarded; upstream `206 Partial Content` is returned verbatim.
- **Two URL shapes** — path-style `/<original-url>` (ghproxy-compatible) **and**
  query-style `/api/proxy?url=...` for environments that mangle paths.
- **Allowlist by default** — hosts must be in `ALLOWED_DOMAINS`; subdomains are
  matched as a suffix. An `open` mode is available for trusted internal use.
- **Queue, don't reject** — requests over `MAX_CONCURRENT_PER_IP` /
  `MAX_CONCURRENT_TOTAL` **block until a slot frees up** instead of returning
  429. Clients that disconnect drop out of the queue automatically.
- **Size cap** — `MAX_FILE_SIZE` rejects too-large transfers before streaming.
- **Server-side redirect following** — download tools (IDM, 迅雷, browser
  built-ins) see the final 200 response, not a chain of 3xx hops with nested
  proxy URLs that some clients refuse to parse.
- **Hardened runtime** — distroless image, non-root user, read-only FS, no
  capabilities, no external Go dependencies (`go.sum` not required).
- **Privacy-preserving stats** — `GET /api/stats` exposes uptime, totals,
  active streams and the 50 most recent downloads *as host + size + status
  only* — no paths or filenames, so the public dashboard can't leak download
  history. Full URLs stay in admin-only docker logs.
- **One-command deploy** — `docker compose up -d` builds and starts everything.

---

## Quick start

```bash
git clone <this repo>
cd download_speedup

# Customise limits and allowlist
cp .env.example .env
$EDITOR .env

docker compose up -d --build
```

Open `http://<your-server>:8080/` in a browser. Paste a URL, click **Generate**,
share the resulting link.

> **Default ports are 8080 / 8443** (not 80 / 443) so the service comes up
> cleanly on servers that already run nginx/Apache on the privileged ports.
> Set `HTTP_PORT=80` in `.env` if you want it on port 80 and nothing else is
> using it.

### Verifying it works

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

## Configuration

All knobs are environment variables. The defaults in `.env.example` are sane
for a small server; tune them up for a busy mirror.

| Variable | Default | What it does |
|---|---|---|
| `HTTP_PORT` / `HTTPS_PORT` | `8080` / `8443` | Host ports nginx binds to. |
| `PUBLIC_BASE_URL` | *(auto)* | Force the scheme+host used in generated links (e.g. `https://dl.example.com`). |
| `NGINX_SERVER_NAME` | `_` | nginx `server_name`. Set this once you have a real domain. |
| `DOMAIN_MODE` | `whitelist` | `whitelist` enforces `ALLOWED_DOMAINS`; `open` allows any host. |
| `ALLOWED_DOMAINS` | GitHub + HF + PyPI + npm | Comma-separated list. Subdomains match by suffix. |
| `MAX_FILE_SIZE` | `10737418240` (10 GiB) | Maximum upstream `Content-Length`. Streams that exceed it are truncated and logged. |
| `REQUEST_TIMEOUT_SECONDS` | `3600` | Hard ceiling on a single download. |
| `UPSTREAM_DIAL_TIMEOUT_SECONDS` | `15` | TCP connect timeout to upstream. |
| `MAX_CONCURRENT_PER_IP` | `32` | Active downloads per IP. Extra requests queue, they aren't rejected. |
| `MAX_CONCURRENT_TOTAL` | `512` | Active downloads server-wide (memory guard). |
| `LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error`. |

### Enabling HTTPS

1. Put `fullchain.pem` and `privkey.pem` in `./nginx/certs/`
   (Let's Encrypt via `certbot certonly --standalone` is the easiest path).
2. Edit `nginx/conf.d/default.conf` and uncomment the `443` server block.
3. Set `NGINX_SERVER_NAME=your.domain.example` and
   `PUBLIC_BASE_URL=https://your.domain.example` in `.env`.
4. `docker compose up -d`.

For automatic renewal, mount your live Let's Encrypt directory into the nginx
container or run `certbot renew --deploy-hook "docker compose restart nginx"`
on the host.

---

## URL formats supported by the proxy

| Form | Example | When to use |
|---|---|---|
| Path-style | `GET /https://github.com/u/r/raw/main/f` | Default. ghproxy-compatible, works with `curl -L`, `wget`, `aria2c`. |
| Query-style | `GET /api/proxy?url=https%3A%2F%2F…` | Path-style URLs may be normalised by an outer CDN; query-style sidesteps that. |
| GitHub blob auto-rewrite | `https://github.com/u/r/blob/main/f` → `raw.githubusercontent.com/u/r/main/f` | Lets users paste the page URL directly. |

Anything else is rejected with HTTP 400.

---

## API reference

### `POST /api/generate`

Validate an upstream URL and return the accelerated link.

```http
POST /api/generate
content-type: application/json

{"url":"https://github.com/owner/repo/releases/download/v1/file.zip"}
```

Response:

```json
{
  "original_url": "...",
  "accelerated_url": "https://dl.example.com/https://github.com/...",
  "host": "github.com",
  "allowed": true
}
```

If the URL is rejected, `allowed:false` plus a `reason` is returned.

### `GET /api/config`

Public configuration: allowlist mode, allowed domains, size limits, rate-limit
settings. Used by the UI to render the "Allowed sources" chip list.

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
    {"timestamp":"…","host":"github.com","bytes":12345678,"status":200,"duration_seconds":12.4}
  ]
}
```

> Privacy note: `recent` items contain **host only**, not the full URL or
> filename, so the publicly-pollable dashboard can't leak download history.
> The full URL is still recorded in docker logs (admin-only) for debugging.

### `GET /healthz`

Returns `{"status":"ok"}` from both nginx (`layer:"nginx"`) and the backend
(`/health` alias on the backend). Used by Docker healthchecks.

---

## Architecture

```
┌──────────┐    HTTPS/HTTP    ┌──────────┐   HTTP(keepalive)   ┌──────────┐
│ Browser  │ ───────────────▶ │  nginx   │ ──────────────────▶ │  Go      │
│  curl    │                  │  (TLS,   │                     │  backend │
│  aria2c  │ ◀─── streaming ─ │  static, │ ◀── streaming ───── │  (proxy) │
└──────────┘                  │  rate-   │                     └────┬─────┘
                              │  limit)  │                          │
                              └──────────┘                          ▼
                                                              upstream host
                                                              (github.com, …)
```

- **nginx** terminates TLS, serves the static frontend, applies edge rate
  limiting, and forwards everything else to the backend with `proxy_buffering
  off` so streams pass through untouched.
- **backend** is a single static Go binary running as `nonroot` in a distroless
  image with a read-only root filesystem and `/tmp` mounted as `tmpfs`.

### File layout

```
download_speedup/
├── docker-compose.yml         # services, healthchecks, limits
├── .env.example               # configuration template
├── README.md
├── backend/                   # Go service (stdlib only)
│   ├── Dockerfile
│   ├── go.mod
│   ├── main.go                # bootstrap, signal handling, healthcheck CLI
│   ├── config.go              # env-driven configuration
│   ├── proxy.go                # streaming proxy + URL normalisation
│   ├── handlers.go            # routes (health, stats, generate, proxy)
│   ├── middleware.go          # recovery, request ID, logging, security headers
│   ├── ratelimit.go           # per-IP / global concurrency cap (queues when full)
│   └── stats.go               # in-memory counters & recent-downloads log
├── nginx/
│   ├── Dockerfile
│   ├── conf.d/default.conf    # edge config, TLS-ready
│   └── certs/.gitkeep         # drop fullchain.pem / privkey.pem here
├── frontend/                  # static UI (no build step)
│   ├── index.html
│   ├── style.css
│   └── app.js
└── logs/                      # bind mount target for nginx + backend
```

---

## Operating notes

- **Bandwidth ≠ free.** The whole point of this service is that *your server*
  pays the egress for every byte. Keep `MAX_FILE_SIZE` and the concurrency
  caps reasonable, and put it behind authentication (basic-auth in nginx,
  or Cloudflare Access) if you do not want it public.
- **Cloudflare / CDN in front?** Use a Cloudflare *worker* or set the page rule
  to disable caching for proxy paths — the free CDN tier caps responses at
  ~100 MiB and will refuse large files. The query-style endpoint
  (`/api/proxy?url=...`) tends to survive third-party normalisation better.
- **Updating allowed domains** is just an `.env` edit + `docker compose up -d`.
- **Logs** are JSON-formatted to stdout (captured by Docker). For long-term
  retention, ship them with a sidecar (Vector, Promtail, etc.).

---

## Development

```bash
cd backend
go build ./...
DOMAIN_MODE=open LISTEN_ADDR=:8080 ./speedup
# in another shell
curl -L http://localhost:8080/https://raw.githubusercontent.com/torvalds/linux/master/README
```

The frontend is plain HTML/CSS/JS — open `frontend/index.html` directly, or
serve it with any static server, and point it at a running backend through
nginx.

---

## License

MIT — see `LICENSE` if you add one.
