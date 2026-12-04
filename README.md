# KVideo-Go

KVideo（视频聚合平台）的 **Go 重写版**：单二进制、前后端一体，重点是 **播放能力** 和 **视频源主动/动态探测**，同时保留访问门禁、限流、SSRF 防护等安全拦截。

> 功能对标上游 [KuekHaoYang/KVideo](https://github.com/KuekHaoYang/KVideo)（MIT），但代码与前端为重新实现，不依赖 Next.js / Node。

---

## 1. 为什么选 Go（而不是 Rust）

用两个功能等价的最小服务（`/blob` 1MiB 分片 + `/fanout` 8 路并行）做了实测，本机 i5-11400 / 32G：

| 指标 | Go 1.26 | Rust 1.100（axum） | 结论 |
|---|---|---|---|
| 空闲 RSS | 9.8 MB | 6.7 MB | Rust 略省，但都在 10MB 级 |
| 负载 RSS（1MiB × 32 并发） | 20.5 MB | 8.8 MB | 对 1GB VPS 都是零头 |
| 分片吞吐 RPS（32 并发） | 4328 | 4992 | Rust +15%（受 loopback 上限影响） |
| **多源并行 fanout（核心路径）** | **497 RPS / p50 31.6ms** | **511 RPS / p50 31.1ms** | **打平**，瓶颈是上游延迟 |
| 单核下 fanout | 514.5 RPS | 514.7 RPS | 完全打平 |
| 增量构建 | **0.24 s** | 2.88 s | Go 快 12× |
| 干净构建 | **14.9 s** | 22.3 s（首次还要拉 96 crates） | Go 更省事 |
| 产物体积 | 6.35 MB（`-s -w`） | 1.40 MB（strip） | Rust 更小 |

**结论：选 Go。** 这个项目是 I/O 密集（聚合搜索 + 流代理），不是 CPU 密集；Rust 的运行时优势只在搬大 body 时体现（+15%），而「源适配器」要天天改，Go 的 1 秒级迭代 + 单命令交叉编译到 Linux 是决定性优势。若将来代理层要做实时转封装/加密，再考虑 Rust 化热点模块。

实测服务起来的真实占用：**12–15 MB RSS**（现网 Next.js 容器 59 MB）。

---

## 2. 功能对照

| 能力 | 旧版（Next.js） | Go 版 |
|---|---|---|
| 多源并行搜索 | SSE，按到达顺序 | SSE，**按健康度排序**，熔断源跳过 |
| 详情/线路解析 | MacCMS `ac=detail`（JSON） | 同协议，**自动识别 XML（RSS）接口**，额外返回**全部线路** |
| 播放 | 直链或 `/api/proxy` 透传 | **主动择优**：同集多线路并发探测，取最快可用的 |
| 源探测 | 无（只有搜索耗时） | **后台主动探测**（默认 5 分钟）+ 播放流探测（TTFB/带宽/分辨率） |
| 排序 | 按优先级固定 | **时间衰减健康分**（30 天半衰期）+ 播放记录参与排序 |\n| 可播筛选 | 无 | **「仅看可播」**：健康分 < 60 的源结果一键隐藏 |\n| 错配纠错 | 无 | **「播错了」**：对某源标记内容错配，30 天内自动避开该源 |\n| 失败处理 | 前端重试 | **熔断 + 半开恢复 + 卡顿回报扣分 + 自动换线路** |
| 分片 | 透传 | **内存 LRU 缓存**（默认 48MB）+ 首片预热 + Range 透传 |
| 时长 | 依赖播放器 | **服务端探测**：清单 EXTINF 求和，播放前即可显示 |
| 广告 | 无 | **HLS 广告块识别与剔除**（关键词/路径/时长网格/重复签名/CUE 标记），播放前整段移除 |
| 弹幕 | 有 | **Canvas 弹幕渲染** + 后端聚合（搜索/评论代理） |
| 直播 | 播放列表 | **M3U / TXT（含 #genre#）/ JSON 自动识别** + 中继 + **批量频道探测**（并发 8，标记死链） |
| 安全 | 密码门禁 | 密码/账号/权限 + 限流 + **SSRF 防护**（DNS 解析后校验、重定向逐跳校验） |
| 部署 | Node 容器 ~60MB | 单二进制 / 容器，systemd 直接跑 |

---

## 3. 架构

```
                 ┌────────────────────────────────────────────┐
  浏览器 ──HTTP──▶│  net/http（Go 1.22 路由 + 中间件）          │
                 │  ├─ 页面：html/template（内嵌，CSP 严格）    │
                 │  └─ API：JSON / SSE                        │
                 └───────┬───────────────┬────────────────────┘
                         │               │
              ┌──────────▼─────┐  ┌──────▼─────────────┐
              │ source 聚合层   │  │ stream 播放层       │
              │ MacCMS 客户端   │  │ ① 清单重写          │
              │ 自定义 headers  │  │ ② 分片缓存/透传     │
              │ 重试/TLS 兜底   │  │ ③ SSRF 网关         │
              └──────────┬─────┘  └──────┬─────────────┘
                         │               │
              ┌──────────▼───────────────▼─────────────┐
              │ health：滑窗成功率 + EWMA 延迟 + 熔断    │
              │         + 流探测评分（0–100）            │
              └──────────┬─────────────────────────────┘
                         │
              ┌──────────▼─────────────┐
              │ prober：定时主动探测     │
              │ + 播放前并发择优(Race)   │
              └────────────────────────┘
```

目录：

```
cmd/kvideo/          main（配置装配、优雅退出）
cmd/mocksource/      本地联调用的 MacCMS/HLS 模拟源
internal/config/     环境变量 + data/sources.json
internal/source/     MacCMS 客户端 + 源注册表（热更新/持久化）
internal/health/     健康评分、熔断器、主动探测调度
internal/stream/     SSRF 网关、HLS 解析/重写、代理、分片缓存、流探测与并发择优
internal/auth/       密码/账号/会话(HMAC)/权限/限流
internal/api/        JSON + SSE 处理器、Web 页面
internal/web/        模板 + 静态资源（全部 embed 进二进制）
deploy/              systemd、nginx 灰度、部署脚本
```

---

## 4. 快速开始（本地）

```bash
# 1) 起一个本地"视频源"（MacCMS 协议 + 真实 HLS 测试流）
go run ./cmd/mocksource -addr 127.0.0.1:18090 -media ./testmedia

# 2) 配置源
cat > data/sources.json <<'JSON'
[{"id":"mock","name":"本地测试源","baseUrl":"http://127.0.0.1:18090","priority":1}]
JSON

# 3) 起服务（本地调试关掉 Secure Cookie，允许代理回环地址）
PORT=3932 ADMIN_PASSWORD=change-me COOKIE_SECURE=false PROXY_ALLOW_PRIVATE=true \
  DATA_DIR=./data go run ./cmd/kvideo

# 4) 打开 http://127.0.0.1:3932 ，密码 change-me
```

生成测试流（可选）：

```bash
ffmpeg -y -f lavfi -i testsrc2=size=1280x720:rate=25 -f lavfi -i sine=frequency=440 -t 12 \
  -c:v libx264 -preset veryfast -pix_fmt yuv420p -g 50 -c:a aac \
  -f hls -hls_time 4 -hls_playlist_type vod \
  -hls_segment_filename testmedia/seg%d.ts testmedia/index.m3u8
```

---

## 5. 配置

见 [.env.example](.env.example)。重点：

| 变量 | 说明 |
|---|---|
| `ADMIN_PASSWORD` / `PREMIUM_PASSWORD` / `ACCOUNTS` | 门禁，留空即开放 |
| `SUBSCRIPTION_SOURCES` 或 `data/sources.json` | 视频源列表（MacCMS JSON 或 XML，自动识别） |
| `SUBSCRIPTION_URLS` | 启动时自动拉取的订阅 JSON 地址（逗号分隔），与本地源合并 |
| `IPTV_SOURCES` | 直播源地址（M3U / TXT / JSON 均可） |
| `KVIDEO_DANMAKU_UPSTREAM` | 弹幕后端（LogVar 兼容 API） |
| `PROBE_INTERVAL_MS` / `PROBE_TIMEOUT_MS` / `PROBE_CANARY` | 主动探测 |
| `MEDIA_CACHE_MB` / `MEDIA_PREFETCH` | 播放优化 |
| `PROXY_ALLOW_PRIVATE` / `PROXY_ALLOW_HOSTS` | SSRF 策略（默认全禁内网） |
| `COOKIE_SECURE` / `TRUST_PROXY` | 部署细节 |

---

## 6. API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET/POST | `/api/auth`、`/api/auth/logout`、`/api/auth/session` | 登录/会话 |
| POST | `/api/search/stream` | SSE 并行搜索 `{query,sources?}` |
| GET | `/api/detail?id=&source=` | 详情（含全部线路） |
| GET | `/api/play/resolve?id=&source=&episode=&title=` | **并发择优**返回候选与最优地址 |
| GET | `/api/proxy?url=&src=&ref=` | 媒体代理（m3u8 重写 + Range + 缓存） |
| GET | `/api/health/sources` | 各源健康分/熔断状态 |
| GET | `/api/probe/stream?url=` | 单条流探测（TTFB/带宽/分辨率） |
| POST | `/api/telemetry/stall` | 播放器卡顿回报（用于扣分/换源） |
| GET | `/api/iptv`、`/api/iptv/stream` | 直播原始列表与中继 |
| GET | `/api/iptv/channels?url=` | 统一频道接口：自动识别 M3U/TXT/JSON，返回 `{format,count,channels}` |
| POST | `/api/iptv/probe` | 批量探测频道（`{channels:[{name,url}]}`，最多 200，返回可播/首字节/错误） |
| GET | `/api/danmaku?action=search|comments` | 弹幕代理 |
| GET | `/api/douban/recommend|image|tags` | 豆瓣推荐/海报代理 |
| GET/POST/DELETE | `/api/sources` | 源管理（需 `source_management`） |
| POST | `/api/sources/import` | 订阅/JSON 批量导入 `{url}` 或 `{json}`（按 baseUrl 去重更新） |
| GET | `/api/sources/export` | 导出源 JSON（备份/迁移） |

---

## 7. 探测与播放策略

**被动记录**：每次搜索/详情/播放都写入 `health`（24 点滑窗成功率 + EWMA 延迟）。

**主动探测**：后台每 `PROBE_INTERVAL_MS`（默认 5 分钟，带抖动）对每个源发一次 canary 搜索；连续 3 次失败熔断 30s，之后半开重试，成功即恢复。

**播放前择优**：`/api/play/resolve` 汇总同集的多条线路（同一源的多线路 + 按标题匹配的健康源），并发探测前 3 条（清单 TTFB → 取最高码率变体 → 首片 Range 测吞吐），第一个健康者胜出，其余作为回退。

**播放中**：
- 清单内所有 URI 重写回 `/api/proxy`，分片走我们的连接池（HTTP/2 + keep-alive）；
- 小分片进 48MB LRU 缓存，回跳/重试不回到源站；
- 播放器 6 秒无进度即上报 `/api/telemetry/stall`，连续 3 次自动切下一条线路；
- 源站 4xx/5xx 会同时记入源健康度，下一次搜索就把它排到后面。

**健康分** = 50% 成功率 + 30% 延迟 + 20% 播放成功率；熔断中强制 ≤5 分。

---

## 8. 安全

- 访问门禁：密码 / 多账号（角色 + 权限）；会话为 HMAC-SHA256 签名 Cookie（HttpOnly、Secure、SameSite=Lax），无服务端状态。
- 限流：登录 5 次/5 分钟；搜索 0.5 rps；媒体代理 20 rps（按 IP 令牌桶）。
- SSRF：只允许 http/https；DNS 解析后逐个 IP 校验（回环/私有/链路本地/CGNAT/组播/ULA 全拒）；重定向逐跳复检；可选域名白名单；`PROXY_ALLOW_PRIVATE=true` 仅用于本地联调。
- 响应头：CSP（禁止内联脚本）、X-Frame-Options、nosniff、no-referrer、Permissions-Policy。
- 容器/服务：非 root、只读根文件系统、`cap_drop: ALL`、`no-new-privileges`、systemd 沙箱。

---

## 9. 部署（灰度）

```bash
# 连接信息全部走环境变量，仓库里不保存任何服务器地址/端口/密钥路径
export KVIDEO_HOST=root@your-server.example.com
export KVIDEO_SSH_PORT=22
export KVIDEO_KEY="$HOME/.ssh/id_ed25519"

# 构建 linux 单文件并推到服务器（systemd 托管，端口 3002）
./deploy/deploy.sh

# nginx：先只加 80 的灰度和名站点，验证后 certbot 签证书
scp deploy/nginx-kvideo-go.conf root@your-server.example.com:/etc/nginx/conf.d/
ssh root@your-server.example.com 'nginx -t && systemctl reload nginx'
```

与现有站点（旧 Next.js，3001）并存，切换只需把 nginx 的 `proxy_pass` 改到 3002；回滚改回 3001。

Docker 方式：`docker compose up -d --build`（镜像基于 alpine，~20MB）。

---

## 10. 测试

```bash
go test ./...        # 单元测试：协议解析、HLS 重写、SSRF、会话/权限/限流
go vet ./...
```

本地端到端脚本化验证：`cmd/mocksource` + 真实 ffmpeg HLS，覆盖 登录 → SSE 搜索 → 详情 → 择优 → 分片代理 → 缓存命中。

---

## 11. 参考与致谢

- [KuekHaoYang/KVideo](https://github.com/KuekHaoYang/KVideo)（MIT）：功能范围与 MacCMS 协议约定，HLS 广告检测启发式移植自此项目。
- [10000ge10000/Summer-Tv](https://github.com/10000ge10000/Summer-Tv)（AGPL-3.0）：**只借鉴产品思路，未复制任何代码**——时间衰减的播放质量排序、「仅看可播」筛选、「播错了」错配排除，均按本项目的 Go/原生 JS 架构独立实现。

## 12. Roadmap

- [x] 播放器内弹幕渲染（Canvas 覆盖层，随播放进度滚动）
- [x] HLS 广告识别与跳过（移植上游启发式，含 CUE 标记与重复签名）
- [ ] 可选 Redis 云同步（收藏/历史/配置）
- [x] IPTV 批量频道探测（单次最多 200 个，并发 8）
- [x] 视频源 XML（MacCMS RSS）自动识别
- [x] 直播源 M3U / TXT / JSON 三种格式自动识别
- [ ] 订阅源自动拉取与更新（`SUBSCRIPTION_SOURCES` 定时刷新）
- [ ] Prometheus 指标导出





