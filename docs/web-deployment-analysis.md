# Linux 服务器 Web 部署可行性分析（聚焦「市场与盯盘」）

> 分析分支：`pi`  
> 分析范围：以仓库当前开源版代码为准，目标是在 Linux 服务器上部署成浏览器访问，无需在用户电脑安装 Electron 桌面客户端。  
> 重点关注：【市场与盯盘】下的「监控中心」「短线连板」「趋势题材」「行情总览」。  
> 实际操作（启动/停止、一键脚本、systemd/Nginx、验收与排障）见 [web-deployment-operations.md](./web-deployment-operations.md)。

## 1. 结论摘要

**可行，但不能“原样零改动”直接暴露到公网。**

当前项目本身已经拆成三层：

```text
React + TypeScript + Vite 前端（frontend/）
          │  HTTP / WebSocket / SSE
          ▼
Go 后端服务（backend/cmd/server，纯 Go + SQLite）
          │
          ├─ 行情/资讯/题材 Provider（新浪、腾讯、东财、财联社、短线侠、通达信 TCP 等）
          ├─ 本地 SQLite（监控、题材、情绪、板块资金采样、设置、通知等）
          └─ 后台调度器（监控引擎、题材采样、情绪同步、主题库刷新等）
```

Electron（`desktop/`）只是启动器 + 本地浏览器会话/桥接的壳，**不是「市场与盯盘」主流程的硬依赖**。市场行情获取、监控规则引擎、SSE 实时推送、自选/规则持久化、飞书/钉钉通知都在 Go 后端完成，可以脱离桌面客户端在 Linux 上常驻运行。

需要注意以下关键问题：

| 级别 | 问题 | 影响 |
| --- | --- | --- |
| **P0** | 后端 Origin 校验只允许 `localhost / 127.0.0.1` 等回环地址（`backend/internal/httpapi/auth.go`） | 通过域名/IP 从浏览器访问时，POST/PUT/DELETE、WebSocket、SSE 等会收到 `403 不允许跨站页面访问本机接口` |
| **P0** | 前端默认请求 `http://127.0.0.1:20081`，且 `VITE_A_STOCK_TOKEN` 会打进静态 JS | 远程用户浏览器会访问自己本机；若把长期 Token 写进前端等于公开 |
| **P0/P1** | 没有 Electron 时缺少东财 `push2` 转发桥和 `nid18` 会话桥 | 东财 push2 系列有客户端指纹/会话门禁，部分行情（资金流向分时、行业/个股资金、监控全市场快照主源等）会退化为直连失败或走新浪/本地采样降级（详见 4.3 数据清单） |
| P1 | 前端 API 基址：默认空 `backendUrl` 走同源相对路径（已改造），也兼容显式 `VITE_A_STOCK_BACKEND_URL` | 无需把域名写进构建产物；开发阶段可用 Vite 代理验证（见 4.2） |
| P1 | 后端默认监听 `127.0.0.1:20081`，无内置静态页面服务、无登录会话体系 | 需要 Nginx/Caddy 提供 HTTPS、静态前端、反向代理和访问控制 |
| P2 | AI 能力依赖 Hermes/Codex 运行时 | 「交给 AI 解读」、连板 AI 题材识别等按钮不可用；但不影响行情、监控规则、异动、雷达、连板/题材基础功能 |
| P2 | 大 V 复盘浏览器登录桥、应用自动更新、打开本地日志等是桌面专属能力 | 不属于「市场与盯盘」核心路径，Web 下静默降级，后续如有需要单独设计 |

**推荐部署形态：**

```text
Internet / 内网用户浏览器
        │ HTTPS + 认证（Nginx auth_basic / SSO / VPN 均可）
        ▼
Nginx / Caddy
  ├─ /            → frontend/dist 静态文件
  └─ /api/、/api/v1/ws/...、/api/v1/monitor/stream
                     → http://127.0.0.1:20081（Go 后端）
                            │
                            └─ /var/lib/easy-stock/*.db、settings.json、logs/
```

---

## 2. 「市场与盯盘」现状与依赖

### 2.1 前端入口

`frontend/src/App.tsx` 中「市场与盯盘」分组包含：

- 监控中心（`MonitorWorkspace.tsx`）
- 短线连板（`LimitUpWorkspace.tsx` 等）
- 趋势题材（`ThemeIndexPanel.tsx` / `lib/theme.ts` 等）
- 行情总览（`MarketOverviewWorkspace.tsx` + `components/market/*`）

这些模块没有直接调用 Electron 的 `window.aStock` 业务桥；`backend.ts` 会优先尝试 `window.aStock.getBackendConfig()`，Web 下不存在该对象时回退到环境变量 `VITE_A_STOCK_BACKEND_URL` / `VITE_A_STOCK_TOKEN`。未配置 `VITE_A_STOCK_BACKEND_URL` 时 `backendUrl` 为空，前端按同源相对路径请求 `/api/...`。少数全局调用（标题栏主题、运行日志、应用更新）在 Web 下是可选/静默降级。

前端是 Hash 路由（如 `#market/sector-flow`），Vite 配置 `base: './'`，静态文件部署不依赖服务端 history fallback，适合 Nginx 直接托管 `frontend/dist`。

### 2.2 监控中心

- 页面：异动预警、智能雷达、触发与规则、关注仓。
- 后端接口：`/api/v1/monitor/*`（`backend/internal/httpapi/monitor.go`、`server.go` 路由）。
- 实时推送：浏览器 `EventSource` 连接 `/api/v1/monitor/stream?symbols=...`，后端通过 SSE 推送实时价；另有按标的订阅的行情 WebSocket `/api/v1/ws/stream?symbols=...`（个股/图表实时行情）。
- 数据源：
  - 实时行情：新浪为主、腾讯兜底（`realtimeFallback`）。
  - 全市场快照：东财 `push2 clist` 为主，**新浪全市场列表兜底**（`monitor_snapshot.go`、`sina/market_snapshot.go`）；东财直连被指纹门禁拦截时可降级到新浪。
  - 日 K / 指数：通达信纯 Go (`gotdx`)、东财、新浪多链回退。
  - 板块排行/分时资金：走行情总览的板块能力，受东财 push2 / 会话门禁影响。
  - 股票搜索：东财建议接口。
- 持久化：`monitor.db`（关注仓、规则、触发事件、持仓批次、监控偏好等），在服务端 SQLite。
- 后台引擎：`RunMonitorEngine` 在 Go 进程内常驻运行；即使没有浏览器页面打开，规则扫描和通知仍可继续执行。
- 通知：飞书/钉钉 Webhook 地址与密钥存 `settings.json`，监控中心「是否启用通知」的开关存 `monitor.db`；都由后端 `notification.Dispatcher` 发送，不依赖桌面端。

### 2.3 短线连板

- 前端：连板梯队、涨停池、情绪曲线。
- 后端：`/api/v1/short-term/limit-up-ladder`、`/api/v1/short-term/emotion-history`、`/api/v1/sources` 等。
- 数据源：
  - 开盘啦/短线侠（`https://api.duanxianxia.com`）题材与涨停池快照；
  - 东财补充价格、换手、历史梯队、涨跌停池；
  - 实时行情与 K 线走新浪/腾讯/通达信/东财回退链。
- 持久化：`theme-radar.db`、`market-emotion.db`。
- 可选 AI：`POST /api/v1/short-term/ladder-theme-ai` 依赖 Hermes/Codex 运行时；无 AI 时不影响连板梯队与情绪基础展示。

### 2.4 趋势题材

- 后端：`/api/v1/themes/overview`、`/api/v1/themes/index`、`/api/v1/themes/screen`、`/api/v1/sector-map` 等。
- 数据源：开盘啦题材榜 + 东财板块/成分 + 腾讯行业强度 + 新浪/通达信行情回退。
- 持久化：`theme-radar.db`（题材/涨停快照与渐进缓存）。
- 无桌面端依赖；东财 `push2` 不可达时部分板块/成分数据会缺失或回退到新浪代表股，页面会显示来源/降级原因。

### 2.5 行情总览

模块分组（`frontend/src/lib/market-overview.ts`）：

- 市场总览：新闻快讯、市场核心指数、盘中共振对比
- 资金结构：资金流向、国家队 ETF 观察、行业趋势强度、行业资金、题材概念、个股资金流入流出、融资融券余额、机构多空单、龙虎榜
- 研究信号：公告雷达、机构观点、产业透视、题材库

对应后端接口主要为 `/api/v1/market/*`、`/api/v1/research/*`、`/api/v1/short-term/*`、`/api/v1/etf*`、`/api/v1/sources` 等。数据源与降级特征：

- 核心指数：快照按 通达信 → 腾讯 → 东财 多路互补；指数走势（K 线）再加新浪作为第四路回退；东财单路失败不一定导致整块不可用。
- 行业强度/资金流：行业强度优先腾讯，资金流榜优先新浪，东财 `push2` 作为兜底（部分板块/成分/题材指数仍主要依赖东财）。
- 资金流向（板块分时资金/分时价格）：东财 `push2` 的 `fflow/kline`、`trends2` 受 `nid18` 会话门禁与指纹门禁影响；后端有本地采样降级（`sector-flow-samples.db`，每 3 分钟采样 `bkzj` 榜单，失败时用本地样本拼接，并标记 `fallback_reason`）。
- 两融、龙虎榜、公告、研报、产业透视：主要走东财 `datacenter-web` / 公告研报接口等，与 `push2` 指纹门禁相对独立。
- 题材库/新闻/公告等：财联社、东财、短线侠；页面展示 `meta.source` 与过期/降级状态。
- 部分按钮（如「交给 AI 解读」）依赖 AI 对话接口，无 Hermes/Codex 时不可用。

> 说明：东财 push2 的反爬/指纹策略是上游行为，不是本项目代码缺陷。代码已经把桌面端 Chromium 桥作为可选增强，Web 端保留直连与回退/降级路径；实际可用度必须在目标 Linux 服务器的出口网络上用真实接口和页面验证。

### 2.6 运行时依赖核对

| 项目 | 结论 | 依据 |
| --- | --- | --- |
| Go 后端 | 可在 Linux 原生运行；纯 Go SQLite（`modernc.org/sqlite`），未发现 CGO 硬依赖 | `backend/go.mod`、`backend/cmd/server/main.go` |
| 前端 | 构建后是静态文件，可由任意静态服务器托管 | `frontend/vite.config.ts`、`package.json` |
| 时区 | 业务使用固定东八区 `AStockLocation`，不依赖服务器系统时区 | `backend/internal/foundation/trading_calendar.go` |
| 数据目录 | 默认 `os.UserConfigDir()/easy-stock`，可用 `A_STOCK_*` 环境变量逐一覆盖 | `backend/cmd/server/main.go` |
| Hermes/Codex | 仅 AI 功能需要；市场与盯盘基础功能不依赖 | `docs/development.md`、`backend/docs/hermes-integration.md` |
| Electron | 仅桌面壳与浏览器登录/东财桥接需要；Web 可用后端 + 前端独立部署 | `desktop/`、`backend/docs/architecture.md` |

---

## 3. 推荐部署方案

### 3.1 构建产物

服务器需要：

- Go 1.26（以 `backend/go.mod` 为准；目标服务器需先安装，本分析机当前未装 `go`，构建需在装好 Go 1.26 的机器上进行）
- Node.js 22.x（当前开发环境为 24，可用）
- Nginx 或 Caddy

构建命令示例：

```bash
cd /opt/easy-stock

# 后端（Linux 目标机原生构建）
cd backend
CGO_ENABLED=0 go build -o /opt/easy-stock/bin/easy-stock-backend ./cmd/server
cd ..

# 前端：默认走同源相对路径，无需设置域名
npm ci
npm run build:frontend
# 可选：确需前后端不同源时，再把后端地址写进构建产物
# VITE_A_STOCK_BACKEND_URL=https://stock.example.com npm run build:frontend
# 产物在 frontend/dist/
```

> 前端默认 `backendUrl` 为空，请求直接走当前站点的 `/api/...`；由 Nginx/Caddy 把 `/api/` 同源反代到 Go 后端即可，换域名/IP/端口不需要重新构建。

### 3.2 后端环境变量（建议全部显式指定）

```bash
A_STOCK_ADDR=127.0.0.1:20081

# 可选：浏览器 Origin 白名单（逗号分隔）。同源请求默认允许，
# 只有反代改写 Host 或前后端不同源时才需要显式配置。
# A_STOCK_ALLOWED_ORIGINS=https://stock.example.com

# 持久化目录（建议使用独立服务用户 + /var/lib/easy-stock）
A_STOCK_SETTINGS_PATH=/var/lib/easy-stock/settings.json
A_STOCK_MONITOR_DB=/var/lib/easy-stock/monitor.db
A_STOCK_MARKET_EMOTION_DB=/var/lib/easy-stock/market-emotion.db
A_STOCK_THEME_RADAR_DB=/var/lib/easy-stock/theme-radar.db
A_STOCK_THEME_LIBRARY_DB=/var/lib/easy-stock/theme-library.db
A_STOCK_SECTOR_FLOW_SAMPLE_DB=/var/lib/easy-stock/sector-flow-samples.db
A_STOCK_REVIEW_DB=/var/lib/easy-stock/reviews.db
A_STOCK_PORTFOLIO_DB=/var/lib/easy-stock/portfolio-inspections.db
A_STOCK_RESEARCH_DB=/var/lib/easy-stock/stock-research.db
A_STOCK_LOG_DIR=/var/lib/easy-stock/logs

# 可选：东财桌面桥（见 4.3；默认不配置则走直连降级）
# A_STOCK_EASTMONEY_PUSH2_BRIDGE_URL=http://127.0.0.1:<port>
# A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN=<token>
# A_STOCK_EASTMONEY_SESSION_BRIDGE_URL=http://127.0.0.1:<port>
# A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN=<token>
```

> `A_STOCK_TOKEN`：如果公网暴露，**不要依赖把 Token 写进 `VITE_A_STOCK_TOKEN`**（静态 JS 谁都能看到）。建议后端只监听 `127.0.0.1`，由 Nginx/Caddy 做 HTTPS + 登录认证；或者后续实现服务端会话登录后再启用 API Token。若使用 `A_STOCK_TOKEN`，必须确认前端不把长期 Token 公开给未认证访问者。

### 3.3 Nginx 示例（静态前端 + API 反代 + SSE/WS）

```nginx
server {
    listen 443 ssl http2;
    server_name stock.example.com;

    ssl_certificate     /etc/letsencrypt/live/stock.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/stock.example.com/privkey.pem;

    # 单用户/小团队建议加访问控制；也可改为 OAuth2 Proxy / VPN
    auth_basic "easy-stock";
    auth_basic_user_file /etc/nginx/.htpasswd;

    root /opt/easy-stock/frontend/dist;
    index index.html;

    location / {
        try_files $uri $uri/ /index.html;
    }

    # REST API
    location /api/ {
        proxy_pass http://127.0.0.1:20081;
        proxy_http_version 1.1;
        # 保留客户端原始 Host（含非默认端口），后端据此做同源 Origin 校验。
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # 监控 SSE：必须关闭缓冲、拉长超时
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;

        # WebSocket upgrade（/api/v1/ws/stream、/api/v1/ai/ws）
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
```

> 后端现已支持同源 Origin 判断与 `A_STOCK_ALLOWED_ORIGINS` 白名单，不再需要重写 `Origin`；保持 `proxy_set_header Host $http_host` 即可。
> 可运行示例文件：`deploy/nginx.conf.example`、`deploy/easy-stock.service.example`、`deploy/easy-stock-bridge.service.example`、`deploy/easy-stock.env.example`。

### 3.4 systemd 示例

```ini
[Unit]
Description=easy-stock backend
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=easy-stock
WorkingDirectory=/opt/easy-stock
EnvironmentFile=/etc/easy-stock.env
ExecStart=/opt/easy-stock/bin/easy-stock-backend
Restart=on-failure
RestartSec=3
# 只保留必要目录读写权限；SQLite 单实例运行，不要同时起多个后端

[Install]
WantedBy=multi-user.target
```

启动后验证：

```bash
systemctl start easy-stock
curl -s http://127.0.0.1:20081/api/health
curl -s http://127.0.0.1:20081/api/v1/sources | head
```

---

### 3.5 一键启停脚本（测试 / 单机服务器）

新增 `scripts/web-stack.sh`，一次管理 Electron/Xvfb 桥接 + Go 后端 + Vite 静态前端预览（前后端与桥接的 PID、日志都在 `.runtime/web-stack/`）：

```bash
# 首次或代码变更后（会构建后端二进制与 frontend/dist）
scripts/web-stack.sh start --env-file /home/pi/tmp/easy-stock-bridge.env --build

# 日常启动/查看状态/停止/重启
scripts/web-stack.sh start --env-file /home/pi/tmp/easy-stock-bridge.env
scripts/web-stack.sh status --env-file /home/pi/tmp/easy-stock-bridge.env
scripts/web-stack.sh stop
scripts/web-stack.sh restart --env-file /home/pi/tmp/easy-stock-bridge.env

# 查看日志（bridge/backend/frontend；不带参数显示日志目录）
scripts/web-stack.sh logs bridge
scripts/web-stack.sh logs backend
scripts/web-stack.sh logs frontend
```

- 默认前端监听 `0.0.0.0:20073`（`A_STOCK_FRONTEND_HOST/PORT` 可改），后端 `127.0.0.1:20081`（`A_STOCK_ADDR` 可改）；前端通过 Vite preview 的 `/api` 代理访问后端，后端统一走桥接。
- `--env-file` 指定桥接 Token/端口/数据目录环境变量；不传时默认读取 `/etc/easy-stock.env`（存在时）或 `A_STOCK_STACK_ENV`。
- 只启动后端（例如排查问题）：`scripts/web-stack.sh start --env-file ... --no-bridge --no-frontend`；不想用桥接时加 `--no-bridge`。
- `stop` 只停止脚本自己启动的进程（按 `.runtime/web-stack/pids`）；如果某些进程是之前手工启动的，需先手动停止（Ctrl+C / kill）再使用脚本。
- 脚本启动时会做健康检查：桥接 `/health`（带 Token）、后端 `/api/health`、前端首页；失败会打印对应日志尾部并清理已启动组件。

## 4. 必须改造 / 建议改造清单

### 4.1 P0：远程 Origin 校验

位置：`backend/internal/httpapi/auth.go`、`backend/internal/httpapi/security_hardening_test.go`。

**已实现（P0）：**

- `allowedBrowserOrigin()` 现在按以下顺序判断：
  1. `Origin` 为空允许；
  2. `Origin: null` / `file://` 仅在有 Token 时允许（桌面端）；
  3. `localhost / 回环 IP` 保持原有开发行为；
  4. `A_STOCK_ALLOWED_ORIGINS` 显式白名单（逗号分隔，如 `https://stock.example.com`）；
  5. 与请求 `Host` 同源（协议为 http/https，Origin 的 host[:port] 与 `Host` 匹配，默认端口已归一化）。
- 反向代理必须保留客户端 Host：Nginx 用 `proxy_set_header Host $http_host;`（见 `deploy/nginx.conf.example`）。
- 该检查同时用于普通请求、OPTIONS 和 WebSocket `CheckOrigin`；非白名单/非同源仍返回 403。
- 已新增单测：同源公网域名/带端口、白名单跨源、未配置白名单的跨源拒绝、WebSocket 同源/白名单。
- 保持 CSRF 底线：不支持 `*` 通配，必须同源或显式白名单。

### 4.2 P0/P1：前端 API 基址与认证（能否只用相对路径，不指定域名？）

**结论：已按同源相对路径实现。**

**已实现（P1）：**

- `resolveBackendConfig()` 在无 Electron bridge、无 `VITE_A_STOCK_BACKEND_URL` 时返回 `backendUrl: ''`（同源）。
- `requestJSON()` 在 `backendUrl` 为空时直接 `fetch('/api/...')`，不拼域名；在显式配置时仍支持绝对地址。
- `buildStreamUrl()`、`monitorLiveBus` 的 `EventSource`、`agent.ts` 的 AI WebSocket 使用 `resolveBackendOrigin()`：有配置用配置，否则用当前页面 `window.location.origin` 构造 `ws(s)://当前站点/...`。
- 前端开发/预览增加 Vite 同源代理：`frontend/vite.config.ts` 把 `/api` 代理到 `http://127.0.0.1:20081`（支持 `ws: true`，可用 `VITE_A_STOCK_BACKEND_PROXY_TARGET` 覆盖），不依赖 Nginx 即可验证相对路径、SSE、WebSocket。
- 新增前端测试覆盖：默认同源、相对 fetch URL、同源 WebSocket/SSE URL。

部署后：不需要把域名写进前端产物，换域名/IP/端口不用重新构建；同源无 CORS 预检，HTTPS 自动使用 `wss://` / 同源 SSE。

注意：

- 后端 Origin 校验仍要求同源或白名单（见 4.1）；Nginx 必须保留 Host（`$http_host`）。
- 若前端部署在子路径（如 `/easy-stock/`），相对 API 路径需要带同样前缀并在 Nginx 去掉前缀后反代到后端 `/api/`；最省事的是部署在站点根路径或独立子域名。

认证建议：

- **最小改动上线**：访问控制放在 Nginx/Caddy（HTTPS + Basic Auth / SSO / VPN），后端仅绑定 `127.0.0.1`；不要把长期 `A_STOCK_TOKEN` 打进 `VITE_A_STOCK_TOKEN` 公开给浏览器。
- **长期改造**：后端增加登录/HttpOnly Cookie 会话，前端不保存长期凭据；`A_STOCK_TOKEN` 仅用于本机/自动化调用。

### 4.3 东财 push2 / nid18 数据清单与替代评估

背景（见 `backend/docs/architecture.md`、`backend/internal/providers/eastmoney/push2_proxy.go`、`session.go`、`desktop/eastmoney-*.cjs`）：

- 东财 `push2` / `push2delay` / `push2his` 及编号镜像按客户端 TLS/浏览器指纹拦截非浏览器请求，Go 直连会被断连（EOF/空响应）；桌面端用 Electron Chromium 网络栈代发（`A_STOCK_EASTMONEY_PUSH2_BRIDGE_URL/TOKEN`）。
- 只有 `fflow/kline` 这条分时资金流路径还需要浏览器页面下发的 `nid18` Cookie；桌面端用隐藏窗口访问东财页面取得（`A_STOCK_EASTMONEY_SESSION_BRIDGE_URL/TOKEN`）。
- 纯 Web 后端未配置桥接时走直连 + 各功能自身降级。下面是**具体抓取的数据与影响范围**，便于评估换成其他数据接口。

#### A. 走 push2 指纹桥（`push2 / push2delay / push2his`）的接口

| 上游接口 | 抓取的数据 | 对应功能 / 后端入口 | 无桥/失败时的现状与回退 |
| --- | --- | --- | --- |
| `push2.eastmoney.com/api/qt/clist/get` | **全市场 A 股快照**：代码、名称、现价、涨跌幅、开盘/最高/最低/昨收、成交量、成交额、换手率、量比、总市值、流通市值（约 5000+ 只，按页并发拉取） | 监控中心「异动预警」「智能雷达」、规则引擎全市场扫描、总控台温度等（`MarketSnapshot`） | 主源；失败/不完整时切到**新浪全市场列表** `Market_Center.getHQNodeData` 兜底（已实现） |
| `push2.eastmoney.com/api/qt/clist/get` | **行业 / 题材概念 / 个股资金流榜**：现价、涨跌幅、主力净流入及占比、超大单/大单/中单/小单净流入及占比 | 行情总览「行业资金」「题材概念」「个股资金流入流出」（`/api/v1/market/flows`） | 默认**新浪资金榜为主 → 东财为兜底**；东财行业/题材失败还可退 `data.eastmoney.com/dataapi/bkzj/getbkzj`（仅主力净流入，无分单明细）；个股资金流无更多兜底 |
| `push2.eastmoney.com/api/qt/clist/get` | **行业趋势强度**：行业涨跌幅、5 日/20 日涨幅、换手率、上涨/下跌家数、主力净流入、领涨股名称及涨幅 | 行情总览「行业趋势强度」、题材/雷达融合（`IndustryMomentum`） | 默认优先腾讯行业强度，东财作为兜底；东财自身失败还可退 `bkzj` 的主净流入字段 |
| `push2.eastmoney.com/api/qt/clist/get` | **板块列表与板块成分股**：板块代码/名称/涨跌幅/总市值/流通市值/主力净流入；成分股价格、涨跌幅、成交量额、市值、主力净流入 | 产业链题材地图 `/api/v1/sector-map`、趋势题材板块表现、ETF 板块序列（`Boards` / `BoardStocks` / `ThemeIndexBoards`） | 板块列表可退 `bkzj`；成分股失败时产业链节点回退到新浪实时行情的代表性个股样本（非完整成分） |
| `push2.eastmoney.com/api/qt/clist/get` | **题材指数板块目录**：`m:90+t:2`（行业）、`m:90+t:3`（概念）的板块代码与名称 | 趋势题材/题材指数板块清单（`ThemeIndexBoards`） | 无独立兜底；失败会影响题材指数的板块目录刷新 |
| `push2his.eastmoney.com/api/qt/stock/kline/get` | **日/周/月等 K 线**：股票/ETF/主板指数/板块/ETF 跟踪指数的开高低收、涨跌幅、成交量额、换手率等（含前复权口径） | 个股/指数 K 线图、题材指数 K 线、监控日线指标与历史计算、ETF 方向/跟踪指数（`KLine`、`BoardKLine`、`MarketIndexSeries`） | 个股/ETF 默认主链是**通达信 TCP 优先 → 东财 → 新浪**；板块/部分指数/ETF 跟踪指数较依赖东财 |
| `push2.eastmoney.com/api/qt/ulist.np/get` | **指数快照**：核心/全球指数的代码、名称、现价、涨跌幅、涨跌额、行情时间 | 行情总览「市场核心指数」、监控基准指数（`MarketIndexes` / `IndexSnapshots`） | 快照多源互补：国内指数通达信优先，腾讯兜底，东财兜底（新浪只作为指数走势/K 线的第四路回退，不参与快照） |
| `push2.eastmoney.com/api/qt/ulist.np/get` | **国家队 ETF 实时价格**：宽基 ETF 最新价、涨跌幅、报价时间（份额/规模另取交易所与东财数据中心数据） | 行情总览「国家队 ETF 观察」（`ETFSubscriptions` 内的 `subscriptionQuotes`） | 该路报价依赖 push2；可替换为腾讯/新浪实时行情接口 |
| `push2.eastmoney.com/api/qt/stock/trends2/get` | **板块当日分时价格序列**：逐分钟价格、均价、成交量额、昨收换算涨跌幅 | 行情总览「资金流向」的价格对照曲线（`SectorPriceIntraday`，`/api/v1/market/sector-price-intraday`） | **不需要 nid18 会话**（代码注释说明该路径可匿名取到，但仍受 push2 指纹门禁/镜像影响）；失败时用本地 `sector-flow-samples.db` 的 3 分钟采样涨跌幅拼接 |
| `push2.eastmoney.com/api/qt/stock/trends2/get` | **个股/ETF/主板指数 1~5 个交易日 1 分钟分时 bars**：逐分钟开高低收、成交量额、均价等 | 行情总览「盘中共振对比」及自动共振选股（`IntradayTrends`，`/api/v1/market/resonance/*`） | 调用链为 **通达信优先 → 东财兜底**；东财失败时可依赖通达信 |
| `push2.eastmoney.com/api/qt/stock/fflow/kline/get` ⚠️ **需要 nid18 会话** | **板块当日逐分钟累计资金流**：主力净流入、小单、中单、大单、超大单（分钟序列） | 行情总览「资金流向」的分时资金曲线（`SectorFlowIntraday`，`/api/v1/market/sector-flow-intraday`）；监控中心的板块资金维度也复用 | 缺少 `nid18` 或指纹被拦时聚合失败；回退到本地每 3 分钟采样的 `sector-flow-samples.db`（只有主力净流入 + 涨跌幅，缺分单明细），`meta.fallback_reason` 会标记降级 |

> 补充：`push2.eastmoney.com/api/qt/stock/get` 在白名单中但当前行情主流程未直接使用；`push2delay`、`82.push2`、`90.push2` 是同一族镜像，走同一套桥接/门禁。

#### B. 东财其他接口（不走 push2 桥，不需要 nid18）

| 上游接口 | 抓取的数据 | 对应功能 | 备注 |
| --- | --- | --- | --- |
| `data.eastmoney.com/dataapi/bkzj/getbkzj` | 行业/概念板块资金流榜单：主力净流入、涨跌幅、5/10 日主力净流入及占比、超大单/大单/小单等（按 key 分多次抓取） | 行情总览「资金流向」榜单、板块列表/行业强度兜底、本地 3 分钟资金采样源 | 非 push2 域，不走 push2 转发桥；若替换需另找板块资金流接口 |
| `push2ex.eastmoney.com/getTopicZTPool`、`getTopicZBPool`、`getTopicDTPool` | 涨停池、炸板池、跌停池：连板数、首封/末封时间、开板次数、涨跌幅、成交额、换手率、行业、涨停统计等 | 短线连板、市场情绪历史、题材库（`LimitUpPool` 等） | 直连；`isPush2QuoteHost` 不包含 `push2ex`，**不经过 push2 桥**；开盘啦/短线侠为优先来源，东财为补充/历史兜底 |
| `datacenter-web.eastmoney.com` | 两融余额、龙虎榜上榜与买卖席位、机构/营业部数据、国家队 ETF 份额等 | 行情总览「融资融券余额」「龙虎榜」「国家队 ETF 观察」 | 非 push2，直连；部分有新浪公告/其他回退 |
| `searchapi.eastmoney.com/api/suggest/get` | A 股/港股按名称、代码、拼音的建议搜索 | 监控中心关注仓搜索、标的选择 | 非 push2；可改用本地目录或腾讯/新浪搜索 |
| 公告/研报/新闻/F10、`dataapi/xuangu/list` | 公司公告、机构研报、新闻、F10 主营/财务、股票目录/概念目录等 | 行情总览「公告雷达」「机构观点」「产业透视」「题材库」、个股研究 | 非 push2；公告正文已有新浪回退 |

#### C. 若考虑替换接口，可优先按以下方向拆解

1. **日/周/月 K 线**：通达信（已有纯 Go 客户端，当前 A 股/ETF 主链）或腾讯 `ifzq/gtimg`、新浪；可先不依赖东财 push2his。
2. **指数快照**：腾讯 `qt.gtimg.cn` / 通达信 / 新浪，现有逻辑已多源互补。
3. **全市场快照**：新浪 `Market_Center` 已实现全市场兜底；也可改用腾讯批量或通达信 TCP，替换东财 `clist` 主源。
4. **板块列表/行业强度/资金流榜**：资金流榜现有链路已优先使用新浪（东财 `clist` 仅兜底），行业强度优先腾讯；可继续用 `data.eastmoney.com/dataapi/bkzj`（非 push2）或接腾讯/同花顺补齐板块与分单明细。东财兜底的个股资金流没有更多回退。
5. **板块分时价格**：腾讯/通达信板块或指数 1 分钟行情；**板块分时资金（五档单净额逐分钟）** 是较难替代的一项，可考虑同花顺/腾讯资金流或保留本地 3 分钟采样降级。
6. **分时共振 bars**：通达信已优先，基本不依赖东财。
7. **涨停/跌停/连板池**：短线侠/开盘啦是优先来源，东财 `push2ex` 只是补充。
8. **搜索/公告/研报/两融/龙虎榜**：本来就不走 push2 桥，可按需保留或替换。

#### D. 无桥部署的策略建议

| 方案 | 工作量 | 效果 | 风险/限制 |
| --- | --- | --- | --- |
| A. 先按无桥部署，接受降级 | 低 | 监控快照可走新浪兜底；指数/分时/K 线多源回退；资金分时等依赖本地采样 | 需在目标服务器实测，东财直连可能大量失败 |
| B. 在 Linux 增加 headless Chromium sidecar（如 Playwright）实现同一桥接 HTTP 协议，注入两个 `*_BRIDGE_*` 环境变量 | 中 | 最接近桌面端行为 | 维护 Cookie/页面自动化、资源占用、上游反爬变化 |
| C. 将上表 A 部分逐项替换为腾讯/新浪/通达信/其他数据源 | 中~高 | 彻底摆脱桌面桥 | 需逐接口核对字段完整性与一致性，周期较长 |

建议先做 A 方案并实测（用 `/api/v1/sources`、行情总览各模块、监控全市场异动），再结合上表决定替换优先级；通常优先替换监控全市场快照、行业/个股资金流和板块分时数据，其他已有回退的链路可以接受降级。

#### E. 采用 Linux headless Chromium 桥接的可行性、实现方式与副作用

**结论：针对东财 push2 / nid18 这条链，功能上基本可以做到和桌面端同等效果，但不能保证 100% 等价。** 前提是：请求确实由 Chromium 网络栈发出、nid18 由真实加载东财页面取得、桥接协议与桌面端保持一致，且服务器出口 IP 没有被上游额外风控。它不能解决 Web 端的 Origin 校验、登录认证问题，也不包含桌面端的雪球/淘股吧浏览器会话、自动更新、Hermes/Codex 等功能。

**兼容性最好的方案：Linux 上用 Electron（固定与桌面端相同的 38.8.6 版本）+ Xvfb 跑一个最小桥接服务，直接复用 `desktop/eastmoney-*.cjs`。** 它比 Playwright/系统 Chromium 更接近桌面端，因为：

1. Chromium/TLS/HTTP2 指纹与桌面端一致（同一 Electron 版本）；
2. 复用现成的 `net.request({session, useSessionCookies:true})` 请求实现，不受浏览器 CORS 限制且自动带会话 Cookie；
3. 复用隐藏 `BrowserWindow` 加载东财页面取 `nid18` 的现成代码（`acquireEastmoneySession`）；
4. Xvfb 提供虚拟显示器，`BrowserWindow({show:false})` 仍按**有头 Electron Chromium**运行，页面不会出现 `HeadlessChrome` UA / `navigator.webdriver` 等明显无头特征，通常比 `--headless=new` 更稳。Electron 官方文档也建议无显示环境用 Xvfb；不优先用 `--headless` / `--ozone-platform=headless`（部分 Electron 版本存在兼容问题）。

**两种落地方式：**

| 方式 | 做法 | 优点 | 缺点 |
| --- | --- | --- | --- |
| **1. Linux Electron + Xvfb（推荐，兼容性最好）** | 用 `xvfb-run` 启动一个精简 Electron 进程，直接复用 `desktop/eastmoney-push2-bridge.cjs`、`desktop/eastmoney-session-bridge.cjs`；用 `BrowserWindow({show:false})` 取 nid18，用 `net.request({session})` 代发 push2 请求 | 网络栈、Cookie 会话、请求头、桥接代码与桌面端完全一致；同一 Electron 版本指纹一致；Xvfb 下不是 headless UA，误判风险最低 | 需要安装 Electron 依赖与 Xvfb（内存充足时资源不是问题）；Linux 桌面发行未官方支持，需要自己做 systemd/xvfb 封装；需随桌面端更新 Electron 并注意系统库 |
| **2. Playwright/Puppeteer + 系统 Chromium `--headless=new`** | Node 常驻服务：持久化 browser context；打开 `https://data.eastmoney.com/bkzj/gn.html` 轮询 `nid18` Cookie；push2 请求通过 CDP `Network.loadNetworkResource`（或同等能走浏览器网络栈的接口）发出 | 不依赖 Electron；可直接用系统 Chromium/Chrome；资源相对可控 | 必须确认请求走 Chromium 网络栈：**Playwright 的 `context.request` / Node fetch 不保证等同于浏览器 TLS/HTTP2 指纹**；需要自己实现桥接 HTTP 服务与冷却逻辑；headless 指纹可能被识别 |

**桥接协议必须与桌面端对齐（后端已写好调用方，只需实现被调方）：**

- 监听 `127.0.0.1` 随机或固定端口，使用随机/固定 Token；后端通过 `A_STOCK_EASTMONEY_PUSH2_BRIDGE_URL/TOKEN`、`A_STOCK_EASTMONEY_SESSION_BRIDGE_URL/TOKEN` 注入。
- `GET /health`（带 `X-A-Stock-Browser-Token`）返回 `{ok:true}`。
- `GET /v1/eastmoney/push2?url=<encoded>`：
  - 只允许 host 匹配 `push2.eastmoney.com`、`push2delay.eastmoney.com`、`push2his.eastmoney.com` 及 `*.push2.eastmoney.com`，路径必须以 `/api/` 开头；
  - 请求头至少包含 `Accept: application/json, text/plain, */*`、`Accept-Language: zh-CN,zh;q=0.9`、`Referer: https://quote.eastmoney.com/`，并复用浏览器会话 Cookie；
  - 成功返回 `{ok:true,data:{status,content_type,body,duration_ms}}`；失败返回 502 `{ok:false,error:code}`；同一 host+route 连续失败要冷却（5 秒指数退避至 60 秒），冷却期间返回 503 `{ok:false,error:'push2_cooldown'}`；
  - 超时约 15 秒、响应体上限 2MB、空响应视为失败。
- `GET /v1/eastmoney/session?refresh=1`：用真实浏览器页面加载 `https://data.eastmoney.com/bkzj/gn.html`，轮询 Cookie `nid18`（约 300ms 一次，超时约 20 秒），返回 `{ok:true,data:{cookie:'nid18=...',expires_at:ISO}}`；缓存到 Cookie 过期（上限约 15 分钟），过期间隔保护 30 秒，并发请求合并。

**副作用与应对：**

| 副作用 | 说明 | 应对建议 |
| --- | --- | --- |
| 内存/CPU/磁盘开销 | Chromium 进程树通常常驻数百 MB 内存，偶发页面加载占 CPU；浏览器与依赖占磁盘 | 独立 systemd 服务，加 `MemoryMax`/`CPUQuota`；单实例；不必要时用 `--disable-gpu`、限制渲染进程；监控内存 |
| Headless 被识别 / 上游风控 | 东财可能检测 `navigator.webdriver`、Headless UA、无头环境特征；`nid18` 拿不到或 push2 仍被断连；服务器机房 IP 比家庭宽带更容易触发验证码/限流 | 用完整 Chrome/Chromium 的 `--headless=new`、合理 UA/locale/时区；保留直连降级与本地采样；控制页面刷新频率；**不要把它当作绕过上游风控的稳定保证**，以实测为准 |
| 上游页面/接口变化 | 东财 `ewtsdk` 下发 Cookie 的页面结构、接口路径、反爬策略变化会导致桥接失效 | 桥接进程与业务进程解耦；健康检查 + 失败告警；保留不支持桥接时的降级路径；记录上游错误码便于排查 |
| 进程生命周期复杂 | 浏览器崩溃、孤儿进程、端口/token 不同步、后端先于桥接启动 | systemd 管理桥接并 `Restart=always`；固定端口或通过文件发现配置；后端启动时读取环境变量，桥接未就绪时后端先直连降级；定期清理残留进程 |
| 安全风险 | 浏览器桥本质是本地 HTTP 转发器，且 Chromium 以 root 运行 `--no-sandbox` 风险高 | 专用非 root 用户；只监听 `127.0.0.1`；Token 校验；严格 URL 白名单；尽量启用 Chromium sandbox（容器内注意权限）；不要暴露桥接端口到公网；及时更新 Chromium |
| 资源/上游请求放大 | 页面刷新、会话重取和多板块分时请求可能触发上游突发限制 | 复用桌面端的冷却/串行策略（分时资金流串行 + 间隔）；会话刷新按 60 秒窗口去重；失败时退避而不是重试风暴 |
| 只覆盖东财 push2 家族 | 其他桌面桥（雪球、淘股吧、X 登录）与更新/AI 运行时不在其中；Web 的 Origin/认证仍需改 | 分阶段立项：先只做东财 push2/session 桥；其他能力单独评估 |
| 合规与条款 | 自动化浏览器获取 Cookie / 代发请求可能触及上游使用条款；项目本身为非商业许可 | 仅个人非商业场景，评估上游条款；如不稳定优先改为官方/替代数据源 |

**已实现（Electron + Xvfb 最小桥接服务）：**

1. 新增 `desktop/eastmoney-bridge-service.cjs`（**不启动完整 `desktop/main.cjs`**）：`app.whenReady()` 后只启动 `createEastmoneyPush2Bridge` 与 `createEastmoneySessionBridge`，复用现有模块；通过 `window-all-closed` 保持后台驻留，收到 `SIGINT/SIGTERM` 时关闭桥接并退出；不加载窗口/更新器/其他浏览器桥。
2. Electron 运行参数：`app.setName('easy-stock')`；默认 `userData` 为 `~/.config/easy-stock-electron-bridge`，可用 `A_STOCK_ELECTRON_USER_DATA` 覆盖（生产建议 `/var/lib/easy-stock/electron-bridge`）；**默认禁用硬件加速**（Xvfb 无硬件 GPU，需要 GPU 时设 `A_STOCK_ELECTRON_DISABLE_GPU=0`）；`A_STOCK_ELECTRON_DISABLE_DEV_SHM=1` 可选。
3. 固定端口/Token：两个桥接模块新增可选 `port` / `token` 参数；服务读取 `A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT`（默认 `20091`）、`A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT`（默认 `20092`）以及两个 `*_BRIDGE_TOKEN`（启动时强制要求非空，生成方式：`openssl rand -hex 24`）。`deploy/easy-stock.env.example` 中已有与后端共享的变量模板。
4. systemd 用专用非 root 用户启动：见 `deploy/easy-stock-bridge.service.example`（`xvfb-run -a -s "-screen 0 1280x1024x24" /opt/easy-stock/node_modules/.bin/electron /opt/easy-stock/desktop/eastmoney-bridge-service.cjs`），启用 `PrivateTmp=true` 保证 Xvfb 可写临时目录。
5. 与后端关系：后端只监听 `127.0.0.1:20081` 并读取同一份 `/etc/easy-stock.env` 中的 `*_BRIDGE_URL/TOKEN`；桥接服务未就绪时后端自动退回直连降级，桥接恢复后自动生效（后端每次请求按配置访问桥接地址）。
6. 测试：新增 `desktop/test/eastmoney-bridge-service.test.cjs`，覆盖固定端口/Token、配置校验、缺失 Token 拒绝启动、双桥启动与关闭；`desktop/test/eastmoney-push2-bridge.test.cjs` / `eastmoney-session-bridge.test.cjs` 原有用例保持通过。

**Ubuntu 依赖包（Electron + Xvfb）：**

```bash
sudo apt-get update
sudo apt-get install -y \
  xvfb xauth ca-certificates fonts-noto-cjk \
  libgtk-3-0 libnss3 libnspr4 libasound2 libgbm1 \
  libatk1.0-0 libatk-bridge2.0-0 libatspi2.0-0 libcups2 \
  libdrm2 libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 \
  libxrandr2 libxss1 libxtst6 libx11-6 libxcb1 libxext6 libxi6 \
  libxshmfence1 libx11-xcb1 libdbus-1-3 libexpat1 \
  libpango-1.0-0 libcairo2 libglib2.0-0 libfontconfig1 libfreetype6 \
  libegl1 libgles2 libgl1
```

- Ubuntu 24.04 上部分包名带 `t64` 后缀（如 `libgtk-3-0t64`、`libasound2t64`、`libatk1.0-0t64`、`libatk-bridge2.0-0t64`、`libcups2t64`、`libglib2.0-0t64`）。若 `apt-get` 报无候选，改用对应的 `t64` 包名或 `apt-cache search` 查找。
- 中文页面渲染/语言环境可再安装 `locales` 并生成 `zh_CN.UTF-8`；服务端设置 `TZ=Asia/Shanghai`、`LANG=zh_CN.UTF-8` 更接近桌面环境（非强制，但建议）。
- 安装后验证缺少的共享库：`ldd node_modules/electron/dist/electron | grep 'not found'`；没有输出即依赖齐全。
- 非 root 专用用户运行；若报 Chromium sandbox 错误，优先检查 `chrome-sandbox` 权限/用户命名空间（Ubuntu 24.04 有 AppArmor 对非特权 user namespace 的限制），容器或权限受限时再评估 `--no-sandbox`（仅限隔离的专用服务用户，不建议 root）。
- `/dev/shm` 很小（容器常见）时加 `--disable-dev-shm-usage`；不要随意加会改变浏览器指纹的参数（如强制无 GPU/UA），除非确认 nid18 获取正常。
- 启动示例：按 `deploy/easy-stock.env.example` 配置好端口和两个 Token 后，执行 `xvfb-run -a -s "-screen 0 1280x1024x24" node_modules/.bin/electron desktop/eastmoney-bridge-service.cjs`；systemd 可直接使用 `deploy/easy-stock-bridge.service.example`。

**落地顺序建议：**

1. 先单独实现并验证桥接服务：`/health` → 取 `nid18` → 转发一条 `push2 clist` 请求 → 转发一条 `fflow/kline` 请求（带 Cookie）。
2. 注入两个 `*_BRIDGE_URL/TOKEN` 环境变量启动后端，对比桌面端与 Web 端 `/api/v1/market/flows`、`/api/v1/market/sector-flow-intraday`、`/api/v1/market/sector-price-intraday`、`/api/v1/monitor/abnormal` 的结果和 `meta.source`。
3. 观察 24~48 小时：内存/CPU、会话刷新频率、失败码、是否触发上游限流；确认后再把桥接服务写入 `deploy/` 与 systemd 文档。

### 4.4 P1：反向代理链路细节

- 监控 SSE：后端已返回 `Content-Type: text/event-stream` 和 `X-Accel-Buffering: no`，Nginx 仍需 `proxy_buffering off` 与长 `proxy_read_timeout`。
- WebSocket：`/api/v1/ws/stream` 与 `/api/v1/ai/ws` 需要 Upgrade/Connection 头；Nginx 仍需用 `Host $http_host` 保留端口，否则同源 Origin 校验可能失配。
- 认证与 SSE/WS 的坑：`auth_basic` 对同源 SSE/WebSocket 通常能继承浏览器已缓存的 Basic 凭据，但个别浏览器/代理可能不重发，导致页面能开但行情流 401。此时可改用（1）后端对 WS/SSE 支持 token 放 query（后端 `authorized()` 已支持 `?token=`，前端 `buildStreamUrl` / `monitorLiveBus` 也会把 token 拼进 query），或（2）cookie/SSO 认证。不要为了 Basic Auth 在 SSE 上硬塞自定义请求头（`EventSource` 不支持自定义头）。
- 安全：公网部署务必使用 HTTPS；后端只监听 `127.0.0.1`；不要将 SQLite、`settings.json`、`logs/` 暴露为静态目录。
- 单实例：监控引擎、采样器、调度器都在后端进程内，SQLite 也是单写者模型，不要同时跑多个后端副本。

### 4.5 P2：AI 与桌面专属能力（非阻塞）

- Hermes/Codex 运行时默认按桌面资源路径查找（`A_STOCK_HERMES_RUNTIME_ROOT` / `A_STOCK_CODEX_RUNTIME_ROOT`），纯 Web 部署默认不装即可。
- 无 AI 时「市场与盯盘」核心链路仍可用；受影响的是「交给 AI 解读」、连板 AI 题材识别、复盘/个股研究等 AI 工作流。
- 雪球/淘股吧持久浏览器会话、应用内自动更新、打开本地日志目录、系统标题栏主题等属于桌面壳能力，不在本次范围；Web 下相关入口会官方降级或隐藏。

---

## 5. 部署后验收清单

### 5.1 只读烟雾测试脚本

仓库提供 `scripts/smoke-web-market-monitor.mjs`（Node，无第三方依赖，只读不修改数据），覆盖基础健康、行情总览、趋势题材/短线连板、监控中心、SSE/WebSocket 首帧：

```bash
# 后端直连（开发环境）
node scripts/smoke-web-market-monitor.mjs --base http://127.0.0.1:20081

# 经 Vite preview 反代验证同源部署
node scripts/smoke-web-market-monitor.mjs --base http://127.0.0.1:20073 --group 基础,推送

# 经 Nginx 部署站点验证（启用 API Token 时传 token；期待东财桥生效时加 --expect-bridge）
node scripts/smoke-web-market-monitor.mjs --base https://stock.example.com --token "$A_STOCK_TOKEN" --expect-bridge
```

- 输出每项 `PASS / WARN / FAIL`、HTTP 状态、耗时、`meta.source` / `fallback_reason` / 条数摘要。
- 有 `FAIL` 时退出码为 1；`--strict` 时 `WARN` 也视为失败；`--group 基础,行情总览,短线题材,监控中心,推送` 可按需筛选。
- 资金分时/价格分时在无桥接或上游失败时会降级到 `local:sector-flow-samples`，普通模式标 `WARN`，加 `--expect-bridge` 时标 `FAIL`，便于验证 Electron/Xvfb 桥接效果。

### 5.2 手工验收清单

1. 健康检查：`GET /api/health` 返回 `ok: true`。
2. 数据源健康：`GET /api/v1/sources` 查看 短线侠、沪深 K 线、东财、新浪、腾讯、财联社 的状态与失败原因。
3. 浏览器访问公网域名：
   - 静态页面正常加载，无资源 404；
   - 打开开发者工具确认 API 请求实际发往公网 origin（不是 `127.0.0.1:20081`）；
   - 执行一次写操作（添加关注仓/创建监控规则）确认 Origin 校验与鉴权通过。
4. 行情总览逐项打开：新闻快讯、市场核心指数、资金流向、行业资金、个股资金、两融、龙虎榜、公告/研报、题材库；记录页面上 `meta.source` / `fallback_reason`。
5. 监控中心：关注仓增删改、创建规则、SSE 实时价连接、触发事件、飞书/钉钉测试通知。
6. 短线连板与趋势题材：涨停梯队、情绪历史、题材榜与题材指数加载情况。
7. 重启与持久化：重启后端后关注仓、规则、设置、通知配置仍在；数据目录有 `monitor.db` 等文件。
8. 断网/重启恢复：SSE 重连、监控引擎后台运行、日志轮转与脱敏正常。

---

## 6. 风险与合规提示

- **许可证**：项目根目录 `LICENSE` 为 PolyForm Noncommercial 1.0.0，允许个人学习/研究/非商业使用；**企业部署、对内/对外提供付费或 SaaS 服务、二次销售等商业用途需先取得作者书面授权**。部署到公司服务器前请确认合规。
- **数据源稳定性**：东方财富、新浪、腾讯、财联社、短线侠、通达信 TCP 等均为公开/非官方接口，可能限流、改字段、按 IP/地域封禁；Linux 服务器出口 IP（尤其海外机房）可能影响可达性。页面和 `/api/v1/sources` 会显示来源与降级信息；实时测试可通过 `A_STOCK_LIVE_TEST=1 go test ./internal/httpapi ./internal/providers -run Live -v` 单独检查。
- **公网安全**：后端 API 包含设置、通知 Webhook、AI Key 配置等敏感接口；在补齐正式认证之前，不要把后端端口直接暴露公网，建议只开 Nginx 443 并使用访问控制/VPN。
- **公平使用上游**：不要高频刷接口或并发多实例，尊重数据源条款与频率限制。

---

## 7. 后续开发建议拆分

1. **后端 Origin 白名单/同源支持**（P0，小改动，含单测）— ✅ 已完成
2. **Web 认证方案落地**（P0/P1：反代认证文档化；后端 Cookie 会话登录未做）— ✅ 反代方案已文档化
3. **前端 API 基址支持相对路径 + 同源构建**（P1）— ✅ 已完成
4. **Linux 部署脚本与 systemd/Nginx 示例**（P1，可放入 `deploy/`）— ✅ 已提供示例文件
5. **东财无桌面桥降级实测报告 + 可选 headless Chromium 桥接服务**（P1/P2）— ✅ Electron + Xvfb 桥接服务已实现并含单测；服务器实机观察待做
6. **「市场与盯盘」关键接口 Linux 实机烟雾测试脚本**（P2，可复用现有 live tests）— ✅ 已实现 `scripts/smoke-web-market-monitor.mjs`

以上文档基于当前分支 `pi` 源码分析，后续开发可直接按章节定位文件与改造点。
