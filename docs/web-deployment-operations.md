# Linux Web 部署启动 / 停止运维手册

本文面向在 Linux 服务器上以浏览器方式使用 easy-stock（不安装 Electron 桌面客户端）的部署与测试场景，说明：

- 如何准备环境与 Token；
- 如何用一键脚本启动/停止/重启/查看状态；
- 如何手动启动和停止各组件；
- 如何用 systemd + Nginx 正式常驻；
- 如何做烟雾验收测试与常见排障。

> 架构与可行性分析、东财 push2 / `nid18` 数据清单见 [web-deployment-analysis.md](./web-deployment-analysis.md)。

> **内网临时运行（不需要 Nginx / systemd）最短路径：**
>
> ```bash
> cd /home/pi/prog/easy-stock
>
> # 首次：从模板生成本地 env（已有 tmp/easy-stock.env 可跳过），填入两个固定 Token
> cp .env.example tmp/easy-stock.env
> chmod 600 tmp/easy-stock.env
>
> # 首次或改代码后：构建并启动桥接 + 后端 + 前端
> scripts/web-stack.sh start --build
>
> # 日常启动 / 查看状态 / 停止（脚本自动加载 tmp/easy-stock.env）
> scripts/web-stack.sh start
> scripts/web-stack.sh status
> scripts/web-stack.sh stop
> ```
>
> 启动后内网浏览器访问 `http://服务器内网IP:20073` 即可；后端由 Vite preview 的 `/api` 代理访问，不需要 Nginx。Node.js 负责前端预览与 Electron 桥接，Go 负责后端。

## 1. 组件与默认端口

```text
浏览器
  └─ 前端（Vite preview / Nginx 静态文件）
       └─ /api 代理 → Go 后端 127.0.0.1:20081
            ├─ 本地 SQLite 数据/设置/监控引擎
            └─ Electron + Xvfb 东财桥接 127.0.0.1:20091/20092
```

| 组件 | 默认监听/地址 | 说明 |
| --- | --- | --- |
| Electron/Xvfb 桥接 | `127.0.0.1:20091`（push2）、`127.0.0.1:20092`（nid18 会话） | 仅本机访问；需要 `A_STOCK_EASTMONEY_*_BRIDGE_TOKEN` |
| Go 后端 | `127.0.0.1:20081` | 只用 `A_STOCK_ADDR` 修改；SQLite 单实例运行 |
| 前端（测试） | `0.0.0.0:20073` | `scripts/web-stack.sh` 使用 Vite preview；可用 `A_STOCK_FRONTEND_HOST/PORT` 修改 |
| 前端（正式） | Nginx `443` | 托管 `frontend/dist`，反代 `/api/` 到后端 |

## 2. 前置依赖

1. **Node.js 22+**（安装前端依赖与 Electron）：在仓库根目录执行 `npm ci`。
2. **Go 1.26**（构建后端二进制，以 `backend/go.mod` 为准）。
3. **Linux Electron 运行库 + Xvfb**（Ubuntu/Debian）：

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

Ubuntu 24.04 部分包名带 `t64` 后缀（如 `libgtk-3-0t64`、`libasound2t64`、`libatk1.0-0t64`、`libatk-bridge2.0-0t64`、`libcups2t64`、`libglib2.0-0t64`）；`apt-get` 报无候选时改用对应 `t64` 名称。安装后可用 `ldd node_modules/electron/dist/electron | grep 'not found'` 检查缺失库。

## 3. 准备环境变量文件

桥接 Token 必须与后端使用的值一致，且建议固定下来（不要每次重启重新生成）。生成示例：

```bash
openssl rand -hex 24   # 作为 A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN
openssl rand -hex 24   # 作为 A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN
```

本地/内网临时运行推荐使用项目内文件 `tmp/easy-stock.env`（`tmp/` 已加入 `.gitignore`，不会提交）：

```bash
cp .env.example tmp/easy-stock.env
chmod 600 tmp/easy-stock.env
# 编辑 tmp/easy-stock.env，把两个 *_BRIDGE_TOKEN 换成 openssl rand -hex 24 的固定值
```

`scripts/web-stack.sh` 的环境文件优先级：`--env-file` / `A_STOCK_STACK_ENV` > `tmp/easy-stock.env` > `/etc/easy-stock.env`。正式多用户/服务器常驻部署仍建议使用 `/etc/easy-stock.env`（从 `deploy/easy-stock.env.example` 复制）。示例内容：

```bash
# 后端
A_STOCK_ADDR=127.0.0.1:20081
# A_STOCK_ALLOWED_ORIGINS=https://stock.example.com   # 同源部署通常不需要

# 数据与日志（建议固定到独立目录）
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

# 东财桥接（端口+Token 两端必须一致）
A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT=20091
A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT=20092
A_STOCK_EASTMONEY_PUSH2_BRIDGE_URL=http://127.0.0.1:20091
A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN=<固定随机值1>
A_STOCK_EASTMONEY_SESSION_BRIDGE_URL=http://127.0.0.1:20092
A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN=<固定随机值2>

# 测试用前端地址（正式 Nginx 部署不需要）
# A_STOCK_FRONTEND_HOST=0.0.0.0
# A_STOCK_FRONTEND_PORT=20073

# 可选 Electron 参数（默认已禁用 GPU，Xvfb 无硬件 GPU）
# A_STOCK_ELECTRON_USER_DATA=/var/lib/easy-stock/electron-bridge
# A_STOCK_ELECTRON_DISABLE_GPU=0       # 需要启用 GPU 时再设 0
# A_STOCK_ELECTRON_DISABLE_DEV_SHM=1   # 容器 /dev/shm 很小时启用
```

> 不要把 Token、`settings.json`、SQLite 数据目录提交到 Git 或暴露为静态文件。

## 4. 一键启停脚本：`scripts/web-stack.sh`

脚本同时管理桥接、后端和前端，PID/日志存放在 `.runtime/web-stack/`：

```text
.runtime/web-stack/
├── pids/{bridge,backend,frontend}.pid
├── logs/{bridge,backend,frontend}.log
└── tmp/
```

### 4.1 常用命令

```bash
cd /home/pi/prog/easy-stock

# 本地/内网测试：自动读取项目内 tmp/easy-stock.env
scripts/web-stack.sh start --build   # 首次或改代码后强制构建
scripts/web-stack.sh start           # 日常启动（复用已有构建产物）
scripts/web-stack.sh status
scripts/web-stack.sh stop
scripts/web-stack.sh restart

# 正式服务器：显式指定 /etc/easy-stock.env
scripts/web-stack.sh start --env-file /etc/easy-stock.env --build
scripts/web-stack.sh status --env-file /etc/easy-stock.env
scripts/web-stack.sh restart --env-file /etc/easy-stock.env
```

### 4.2 选项

| 选项 | 说明 |
| --- | --- |
| `--env-file PATH` | 指定环境变量文件；未指定时自动查找 `tmp/easy-stock.env` → `/etc/easy-stock.env`，也可用环境变量 `A_STOCK_STACK_ENV` 指定 |
| `--build` | 强制重新构建后端和前端（默认仅在二进制或 `frontend/dist/index.html` 不存在时构建） |
| `--no-bridge` | 不启动 Electron 桥接，不要求桥接 Token；后端走直连降级 |
| `--no-frontend` | 只启动桥接/后端，不启动前端 |
| `-h/--help` | 显示帮助 |

### 4.3 日志

```bash
# 查看日志目录
scripts/web-stack.sh logs

# 跟踪某个组件日志
scripts/web-stack.sh logs bridge
scripts/web-stack.sh logs backend
scripts/web-stack.sh logs frontend
```

日志文件固定为 `.runtime/web-stack/logs/{bridge,backend,frontend}.log`。

### 4.4 注意事项

- 脚本的 `stop` **只停止脚本自己启动并写入 `.runtime/web-stack/pids/` 的进程**。如果你之前是手工前台启动（`xvfb-run ...`、`go run ...`、`vite ...`），请先 Ctrl+C 或手动 kill，再使用脚本启动，否则脚本会提示端口已被占用。
- 启动时会依次做健康检查：桥接 `/health`（带 Token）→ 后端 `/api/health` → 前端首页；失败会打印对应日志尾部并清理已启动组件。
- 后端修改环境变量（尤其桥接 URL/Token）后必须重启后端；桥接 Token 修改后桥接和后端都要重启。
- 前端默认 `0.0.0.0:20073`，仅适合测试；正式暴露公网请改用 Nginx + HTTPS + 访问认证。

## 5. 手动启动 / 停止（排障用）

### 5.1 启动桥接（前台，另开终端保持运行）

```bash
cd /home/pi/prog/easy-stock
set -a
source /etc/easy-stock.env
set +a

xvfb-run -a -s "-screen 0 1280x1024x24" \
  node_modules/.bin/electron desktop/eastmoney-bridge-service.cjs
```

成功日志：

```text
[eastmoney-bridge] ready push2=http://127.0.0.1:20091 session=http://127.0.0.1:20092
```

D-Bus / GPU 初始化报错通常无害；若需要后台临时运行可用 `nohup ... > /tmp/eastmoney-bridge.log 2>&1 &`，停止用 `Ctrl+C` 或 kill 对应进程组。

### 5.2 启动后端

```bash
cd /home/pi/prog/easy-stock
set -a
source /etc/easy-stock.env
set +a

# 方式一：直接运行 Go（开发/排障）
cd backend
go run ./cmd/server

# 方式二：运行构建后的二进制（脚本/生产使用）
cd /home/pi/prog/easy-stock
A_STOCK_ADDR=127.0.0.1:20081 ./desktop/bin/easy-stock-backend
```

后端只监听 `127.0.0.1:20081`，由前端代理或 Nginx 访问。启动后验证：

```bash
curl --noproxy '*' http://127.0.0.1:20081/api/health
```

### 5.3 启动前端

**测试方式（Vite 开发服务器，热更新）**：

```bash
cd /home/pi/prog/easy-stock
npm run dev:frontend
# 或允许局域网/外网访问：
cd frontend && ../node_modules/.bin/vite --host 0.0.0.0 --port 20073
```

**测试方式（Vite preview，使用构建产物）**：

```bash
cd /home/pi/prog/easy-stock
npm run build:frontend
cd frontend
../node_modules/.bin/vite preview --host 0.0.0.0 --port 20073 --strictPort
```

浏览器打开 `http://服务器IP:20073`。前端默认请求同源 `/api/...`，由 Vite 代理到 `http://127.0.0.1:20081`。

### 5.4 停止顺序（手工启动时）

建议反向停止：前端 → 后端 → 桥接。前台进程直接 `Ctrl+C`；后台进程用 `kill -TERM <pid>`，Electron 用 `kill -TERM -<进程组号>` 避免留下 Xvfb/Electron 子进程。

## 6. 正式常驻：systemd + Nginx

示例文件均在 `deploy/`：

- `deploy/easy-stock.env.example`：环境变量模板；
- `deploy/easy-stock-bridge.service.example`：Electron/Xvfb 桥接 unit；
- `deploy/easy-stock.service.example`：Go 后端 unit；
- `deploy/nginx.conf.example`：HTTPS 静态前端 + `/api/` 反代（含 SSE/WS、`Host $http_host`）。

准备服务用户、目录和构建产物（示例按 `/opt/easy-stock`、`/var/lib/easy-stock` 部署）：

```bash
sudo useradd --system --home /var/lib/easy-stock --shell /usr/sbin/nologin easy-stock 2>/dev/null || true
sudo mkdir -p /opt/easy-stock/bin /var/lib/easy-stock/logs
sudo chown -R easy-stock:easy-stock /var/lib/easy-stock

cd /opt/easy-stock
npm ci
npm run build:frontend
(cd backend && CGO_ENABLED=0 go build -o /opt/easy-stock/bin/easy-stock-backend ./cmd/server)
```

复制并启用 systemd：

```bash
sudo cp deploy/easy-stock.env.example /etc/easy-stock.env
sudo chmod 600 /etc/easy-stock.env
sudo vim /etc/easy-stock.env   # 填固定 Token 与数据目录

sudo cp deploy/easy-stock-bridge.service.example /etc/systemd/system/easy-stock-bridge.service
sudo cp deploy/easy-stock.service.example /etc/systemd/system/easy-stock.service
sudo systemctl daemon-reload
sudo systemctl enable --now easy-stock-bridge
sudo systemctl enable --now easy-stock
```

Nginx 配置示例：

```bash
sudo cp deploy/nginx.conf.example /etc/nginx/sites-available/easy-stock.conf
# 修改 server_name、证书路径、root=/opt/easy-stock/frontend/dist
sudo ln -s /etc/nginx/sites-available/easy-stock.conf /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx
```

正式前端静态文件位于 `/opt/easy-stock/frontend/dist`（上面已通过 `npm run build:frontend` 生成）；Nginx 直接托管该目录即可。

常用运维命令：

```bash
sudo systemctl status easy-stock-bridge easy-stock
sudo systemctl restart easy-stock-bridge easy-stock
sudo systemctl stop easy-stock-bridge easy-stock
journalctl -u easy-stock-bridge -f
journalctl -u easy-stock -f
```

> 后端本地实例与 systemd 实例不要同时运行同一数据目录（SQLite 单写者）；切换前先停掉测试脚本或其他进程。

## 7. 验收与烟雾测试

### 7.1 快速健康检查

```bash
# 后端
curl --noproxy '*' http://127.0.0.1:20081/api/health

# 前端（测试端口）
curl --noproxy '*' -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:20073/

# 桥接（Token 来自 env 文件）
set -a; source /etc/easy-stock.env; set +a
curl --noproxy '*' -H "X-A-Stock-Browser-Token: $A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN" http://127.0.0.1:20091/health
curl --noproxy '*' -H "X-A-Stock-Browser-Token: $A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN" http://127.0.0.1:20092/health
```

### 7.2 市场与盯盘烟雾脚本

```bash
# 经测试前端代理验证（含 SSE/WS 首帧）
node scripts/smoke-web-market-monitor.mjs --base http://127.0.0.1:20073 --group 基础,推送

# 经 Nginx 部署站点验证（启用 API Token 时传 --token）
node scripts/smoke-web-market-monitor.mjs --base https://stock.example.com --token "$A_STOCK_TOKEN"

# 验证东财分时桥接是否生效（降级到 local:sector-flow-samples 会判 FAIL）
node scripts/smoke-web-market-monitor.mjs --base http://127.0.0.1:20081 --group 行情总览 --expect-bridge --timeout 30000
```

分组：`基础`、`行情总览`、`短线题材`、`监控中心`、`推送`。脚本只读，不修改数据；有 `FAIL` 退出码为 1，`--strict` 时 `WARN` 也判失败。

东财桥接生效时，关键接口应返回：

- `/api/v1/market/sector-flow-intraday?codes=BK0429`：`meta.source=eastmoney:board-intraday-flow`
- `/api/v1/market/sector-price-intraday?codes=BK0429`：`meta.source=eastmoney:board-intraday-trend`

### 7.3 仓库自动化测试（可选）

```bash
cd /home/pi/prog/easy-stock
cd backend && go test ./... && go vet ./... && cd ..
TMPDIR=/home/pi/tmp/vite-tmp NODE_ENV=test npm --workspace frontend test -- --run
npm run build:frontend
TMPDIR=/home/pi/tmp/desktop-test-tmp NODE_ENV=test npm --workspace desktop test
```

## 8. 常见问题排障

| 现象 | 排查/处理 |
| --- | --- |
| 脚本报端口已被占用 | 旧的桥接/后端/前端还在运行；用 `ss -ltnp \| grep -E '20073\|20081\|20091\|20092'` 找到并停止；脚本的 `stop` 只管理自己记录的 PID |
| 桥接日志只有 D-Bus/GPU 报错 | D-Bus 无桌面会话属正常；服务已默认禁用硬件加速（`A_STOCK_ELECTRON_DISABLE_GPU` 默认开启），成功标志是出现 `[eastmoney-bridge] ready ...` 且 `20091/20092` 监听 |
| 桥接启动报缺少 Token | env 文件未加载或 `*_TOKEN` 为空；检查 `--env-file` 路径和变量名 |
| 分时资金/价格显示 `local:sector-flow-samples` | 桥接未启动、Token 不匹配、`nid18` 获取失败或东财临时限流；先查桥接 `/health`、`/v1/eastmoney/session` 和 `logs bridge` |
| 前端页面提示后端未连接 | 后端未启动/端口不对；确认 `127.0.0.1:20081/api/health` 与 Vite/Nginx 的 `/api` 代理目标一致 |
| 浏览器跨域/403 | 后端同源校验依赖保留客户端 Host：Nginx 需 `proxy_set_header Host $http_host;`；跨源部署时配置 `A_STOCK_ALLOWED_ORIGINS` |
| 监控快照来源显示 `sina:market_center` | 东财 `clist` 上游暂时不可用时的既有兜底，功能可用；不代表桥接失败（分时资金/价格仍应显示东财） |
| Electron 报 Chromium sandbox 错误 | 使用非 root 专用用户；Ubuntu 24.04 注意 AppArmor 对非特权 user namespace 限制；容器/受限环境才考虑 `--no-sandbox`（不推荐 root） |
| Xvfb 启动失败 | 确认 `xvfb-run`、`xauth` 已安装且运行用户可写临时目录；systemd 示例已设 `PrivateTmp=true` |
| 改完 Token 后后端仍连不上桥接 | 后端只在启动时读取环境变量，重启后端；同时确认桥接和 `*_BRIDGE_URL` 端口一致 |

## 9. 升级与备份

- **备份**：升级前备份 `/var/lib/easy-stock/`（或你配置的 `A_STOCK_*` 数据目录）与 `/etc/easy-stock.env`。
- **升级代码**：`git pull` 后执行 `npm ci`（锁文件变化时），再用 `scripts/web-stack.sh restart --env-file ... --build` 或 systemd 重新构建/重启。
- **Token 轮换**：修改 env 文件中两个 `*_BRIDGE_TOKEN` 后，重启桥接和后端（systemd：`systemctl restart easy-stock-bridge easy-stock`）。
- **合规提示**：项目使用 PolyForm Noncommercial 1.0.0，商业部署/对外服务需先取得作者书面授权；公网部署务必启用 HTTPS 和访问认证，不要暴露后端（20081）和桥接（20091/20092）端口。

## 10. 相关文件

| 文件 | 说明 |
| --- | --- |
| `.env.example` | 本地/内网临时运行环境变量模板（复制为 `tmp/easy-stock.env`） |
| `tmp/easy-stock.env` | 个人本地环境变量文件（已 gitignore，脚本自动加载） |
| `scripts/web-stack.sh` | 一键启停/状态/日志 |
| `scripts/smoke-web-market-monitor.mjs` | 市场与盯盘烟雾验收脚本 |
| `desktop/eastmoney-bridge-service.cjs` | Electron/Xvfb 东财桥接服务入口 |
| `deploy/easy-stock.env.example` | 环境变量模板 |
| `deploy/easy-stock-bridge.service.example` | 桥接 systemd unit |
| `deploy/easy-stock.service.example` | 后端 systemd unit |
| `deploy/nginx.conf.example` | Nginx HTTPS + 反代示例 |
| `docs/web-deployment-analysis.md` | 架构、数据清单与可行性分析 |
