# KVideo-Go

KVideo 视频聚合平台的 **Go 重写版**：单二进制、前后端一体，保留 KVideo 的多源聚合与播放能力，额外强化了源探测、自动择优与安全拦截。

- 原项目：[KuekHaoYang/KVideo](https://github.com/KuekHaoYang/KVideo)（MIT），本项目为独立重写，仅保留协议与功能约定。
- 运行时：Go 1.26，`net/http` + `html/template`，模板与静态资源全部编译进二进制。

---

## 1. 为什么用 Go

- **单文件交付**：`CGO_ENABLED=0` 交叉编译出约 10 MB 的 Linux 可执行文件，systemd 直接跑，无 Node 运行时。
- **内存占用低**：常驻约 10–15 MB（对比 Node 版容器约 60 MB）。
- **并发模型贴合场景**：多源并行搜索、并发探测、流代理都是 I/O 等待，goroutine 足够且代码直白。
- **迭代快**：改一个源适配器，秒级重新编译部署。

---

## 2. 功能

| 能力 | 说明 |
|---|---|
| 多源聚合搜索 | SSE 流式返回，按健康分排序；**搜索范围隔离**（普通 / 高级 / 全部，普通访客强制普通） |
| 搜索历史 | 最近 12 条关键词，一键复用与清空 |
| 源健康度 | 主动探测 + 被动记录，30 天半衰期衰减，连续失败熔断并在 30s 后半开重试 |
| 播放择优 | 同一集多条线路并发探测（清单 TTFB → 最高码率变体 → 首片吞吐），先可用者胜出 |
| HLS 代理 | 清单重写、分片走本机、Range 透传、48MB 分片 LRU、首片预热、失败自动换线路 |
| 播放模式 | **VPS 中转 / 浏览器直连** 可切换（设置页与播放器均可切）；直连失败自动回退中转 |
| 时长探测 | 服务端解析 EXTINF，播放前即可显示总时长 |
| 广告跳过 | HLS 广告块识别（CUE 标记 / 关键词 / 路径 / 时长网格 / 重复签名），出清单前整段剔除 |
| 弹幕 | Canvas 覆盖层渲染，后端聚合弹幕接口（搜索剧集 + 拉取评论） |
| 直播 | M3U / TXT / JSON 播放列表自动识别，批量频道探测标记死链 |
| 视频源格式 | MacCMS JSON 与 XML(RSS) 按响应体自动识别，无需配置 |
| 片单 | 收藏与观看历史（含**观看进度与断点续播**），支持旧版数据一键迁移 |
| 可播检测 | 使用源自身的 Referer/UA 探测，失败时明确返回 `playable:false`，不再把失败线路标成“可用” |
| 访问控制 | 密码 / 多账号 / 权限，高级（premium）源分组隔离 |

---

## 3. 快速开始

```bash
# 1) 本地模拟源（MacCMS + 真实 HLS 测试流）
go run ./cmd/mocksource -addr 127.0.0.1:18090 -media ./testmedia

# 2) 配置视频源
cat > data/sources.json <<'JSON'
[{"id":"mock","name":"本地测试源","baseUrl":"http://127.0.0.1:18090","priority":1}]
JSON

# 3) 启动（本地调试：关闭 Secure Cookie、允许代理回环地址）
PORT=3932 ADMIN_PASSWORD=change-me COOKIE_SECURE=false PROXY_ALLOW_PRIVATE=true \
  DATA_DIR=./data go run ./cmd/kvideo
```

打开 `http://127.0.0.1:3932`，用你设置的 `ADMIN_PASSWORD` 登录。

生成真实测试流（可选）：

```bash
ffmpeg -y -f lavfi -i testsrc2=size=1280x720:rate=25 -f lavfi -i sine=frequency=440 -t 12 \
  -c:v libx264 -preset veryfast -pix_fmt yuv420p -g 50 -c:a aac \
  -f hls -hls_time 4 -hls_playlist_type vod \
  -hls_segment_filename testmedia/seg%d.ts testmedia/index.m3u8
```

---

## 4. 配置

完整示例见 [.env.example](.env.example)，源配置示例见 [sources.example.json](sources.example.json)。

| 变量 | 说明 |
|---|---|
| `ADMIN_PASSWORD` / `PREMIUM_PASSWORD` / `ACCOUNTS` | 访问门禁；留空则站点开放 |
| `SUBSCRIPTION_SOURCES` 或 `data/sources.json` | 视频源列表（MacCMS JSON/XML） |
| `SUBSCRIPTION_URLS` | 启动时自动拉取的订阅地址（逗号分隔） |
| `IPTV_SOURCES` | 直播源地址（M3U / TXT / JSON） |
| `KVIDEO_DANMAKU_UPSTREAM` | 弹幕后端地址 |
| `PROBE_INTERVAL_MS` / `PROBE_TIMEOUT_MS` / `PROBE_CANARY` | 手动源健康检测的冷却间隔、超时和探测词 |
| `MEDIA_CACHE_MB` / `MEDIA_PREFETCH` / `MEDIA_SKIP_ADS` | 播放优化与广告跳过 |
| `PROXY_ALLOW_PRIVATE` / `PROXY_ALLOW_HOSTS` | SSRF 策略（公网部署必须保持 false） |
| `COOKIE_SECURE` / `TRUST_PROXY` | 部署相关 |

---

## 5. API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET/POST | `/api/auth`、`/api/auth/logout`、`/api/auth/session` | 登录与会话 |
| POST | `/api/search/stream` | SSE 并行搜索 `{query, sources?}` |
| GET | `/api/detail?id=&source=` | 详情（含全部线路） |
| GET | `/api/play/resolve?id=&source=&episode=&title=` | 并发择优，返回候选与最优地址 |
| GET | `/api/proxy?url=&src=&ref=` | 媒体代理（清单重写 + Range + 缓存 + 广告剔除） |
| GET | `/api/health/sources` | 各源健康分与熔断状态 |
| GET | `/api/probe/stream?url=` | 单条流探测（TTFB / 带宽 / 分辨率 / 时长） |
| POST | `/api/telemetry/stall` | 播放器卡顿回报 |
| GET | `/api/iptv/channels?url=` | 统一频道接口（M3U/TXT/JSON 自动识别） |
| POST | `/api/iptv/probe` | 批量频道探测（≤200，并发 8） |
| GET | `/api/danmaku?action=search\|comments` | 弹幕代理 |
| GET | `/api/douban/recommend\|image\|tags` | 豆瓣推荐与海报代理 |
| GET/POST/DELETE | `/api/sources` | 源管理（需 `source_management`） |
| POST | `/api/sources/import` | 订阅 / JSON 批量导入 |
| GET | `/api/sources/export` | 导出源 JSON |

---

## 6. 架构

```
                 ┌────────────────────────────────────────────┐
  browser ──────▶│  net/http（路由 + 中间件 + 安全头 + 限流）    │
                 │  ├─ 页面：html/template（内嵌、CSP 严格）    │
                 │  └─ 接口：JSON / SSE                        │
                 └───────┬───────────────┬────────────────────┘
                         │               │
              ┌──────────▼─────┐  ┌──────▼─────────────┐
              │ source 聚合层   │  │ stream 播放层       │
              │ MacCMS JSON/XML │  │ 清单重写 / 分片缓存  │
              │ 重试 / TLS 兜底 │  │ SSRF 网关 / 广告剔除 │
              └──────────┬─────┘  └──────┬─────────────┘
                         │               │
              ┌──────────▼───────────────▼─────────────┐
              │ health：衰减成功率 + EWMA 延迟 + 熔断     │
              │ prober：定时主动探测 + 播放前并发择优     │
              └────────────────────────────────────────┘
```

```
cmd/kvideo/          main（装配、优雅退出）
cmd/mocksource/      本地联调用的 MacCMS/HLS 模拟源
internal/config/     环境变量与数据目录
internal/source/     MacCMS 客户端（JSON/XML）、源注册表、订阅导入
internal/health/     健康评分、衰减、熔断、主动探测调度
internal/stream/     SSRF 网关、HLS 解析重写、代理缓存、流探测、广告识别
internal/iptv/       直播源解析（M3U / TXT / JSON）
internal/auth/       会话、权限、限流
internal/api/        HTTP 接口与页面处理器
internal/web/        模板与静态资源（embed 进二进制）
deploy/              systemd、nginx、部署脚本
```

---

## 7. 探测与播放策略

- **被动记录**：搜索、详情、播放的每次结果都写入健康分。
- **主动探测**：默认每 5 分钟（带抖动）对每个源发一次 canary 搜索；连续 3 次失败熔断，30 秒后半开。
- **播放前**：`/api/play/resolve` 汇总同集线路，并发探测前 3 条，选第一个可用且最快的。
- **播放中**：分片代理走本机连接池与小缓存；6 秒无进度即上报卡顿，连续 3 次自动换线路。
- **排序**：健康分 = 50% 成功率 + 30% 延迟 + 20% 播放成功率，成功率按 30 天半衰期衰减。

---

## 8. 安全

- 会话：HMAC-SHA256 签名的 HttpOnly Cookie（无服务端状态）。
- 限流：登录、搜索、媒体代理、频道探测分别限速。
- SSRF：仅 http/https，DNS 解析后拒绝回环 / 私有 / 链路本地 / CGNAT / ULA，重定向逐跳复检，可选域名白名单；媒体代理、IPTV 播放列表、海报代理共用同一网关。
- 响应头：CSP（禁内联脚本）、nosniff、X-Frame-Options、no-referrer、Permissions-Policy。
- 服务：systemd 沙箱、容器非 root / 只读根文件系统 / 丢弃 capabilities。

---

## 9. 部署

### 9.1 Docker 一键部署

镜像由 GitHub Actions 自动构建并推送到 GHCR（见 `.github/workflows/docker-publish.yml`）。\n\n> 首次使用：GHCR 包默认私有，去 GitHub 仓库 → Packages → `kvideo-go` → Package settings → Change visibility 设为 Public 即可匿名拉取；不想公开就先 `echo <你的 PAT> | docker login ghcr.io -u <用户名> --password-stdin`。\n\n服务器上一条命令即可启动：

```bash
docker run -d --name kvideo-go --restart unless-stopped \
  -p 3002:3000 \
  -e ADMIN_PASSWORD='换成你自己的密码' \
  -e PROXY_ALLOW_PRIVATE=false \
  -v kvideo-data:/data \
  ghcr.io/byodod/kvideo-go:latest
```

常用变体：

```bash
# 带 IPTV 直播源与弹幕后端
docker run -d --name kvideo-go --restart unless-stopped \
  -p 3002:3000 \
  -e ADMIN_PASSWORD='换成你自己的密码' \
  -e IPTV_SOURCES='https://example.com/live.m3u' \
  -e KVIDEO_DANMAKU_UPSTREAM='http://127.0.0.1:9321/<token>' \
  -v kvideo-data:/data \
  ghcr.io/byodod/kvideo-go:latest

# 查看日志 / 停止 / 升级
docker logs -f kvideo-go
docker rm -f kvideo-go
docker pull ghcr.io/byodod/kvideo-go:latest && docker rm -f kvideo-go && <上面的 run 命令>
```

不想用 GHCR 镜像时，可在仓库内本地构建：

```bash
docker compose up -d --build     # 读取 .env，映射 127.0.0.1:3002
```

### 9.2 二进制 + systemd

```bash
export KVIDEO_HOST=root@your-server
export KVIDEO_SSH_PORT=22
export KVIDEO_KEY="$HOME/.ssh/id_ed25519"
./deploy/deploy.sh          # 编译 linux 单文件 → 上传 → systemd 启动（端口 3002）
```

nginx 反代示例见 [deploy/nginx-kvideo-go.conf](deploy/nginx-kvideo-go.conf)。

---

## 10. 参考与致谢

- [KuekHaoYang/KVideo](https://github.com/KuekHaoYang/KVideo)（MIT）：项目原型与 MacCMS 协议约定，HLS 广告检测启发式参考自该项目。
- [10000ge10000/Summer-Tv](https://github.com/10000ge10000/Summer-Tv)（AGPL-3.0）：借鉴了「本机播放质量排序」「仅看可播」筛选、「播错了」错配排除的产品思路；**未复制任何代码**，相关能力均按本项目的 Go / 原生 JS 架构独立实现。

---

## 11. 测试

```bash
go vet ./...
go test ./...
```

覆盖：MacCMS JSON/XML 解析（含字段类型不一致的真实站点样本）、HLS 清单解析与重写、广告识别、SSRF 黑白名单、会话与权限、限流、健康衰减与熔断、流探测、端到端流程（登录 → SSE 搜索 → 详情 → 择优 → 分片代理与缓存 → 卡顿回报）。




