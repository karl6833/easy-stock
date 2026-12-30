# 趋势题材「题材快照」历史回放设计

日期：2026-12-30。状态：已确认口径，按本设计开工（入库脚本优先）。

## 1. 摘要

需求：趋势题材雷达右上角【题材快照】增加日期选择，可选过去 20 个交易日；选择后整个工作台按所选交易日展示，实时模式保持现状。

实测结论（2026-12-30）：

- 短线侠/开盘啦 `POST /req/getPlateRotatData` 一次返回最近 20 个交易日 × 每日前 10 题材的完整矩阵（排名、代码、名称、强度、当日涨跌幅）。`days` 只支持 10 或 20，`dates` 参数被上游禁用（返回 400「不支持自定义日期区间」）。
- `POST /req/getLongByPlate` 按题材返回 20 个交易日每日的龙一至龙五；部分日期 `stocks: []`（当日无领涨股）。
- 腾讯行业板块日 K（`newfqkline`，板块代码 `pt...`，60 根日线）可精确还原每日的日/5日/20日涨幅（已与实时值核对一致）；行业上涨/下跌家数与领涨股无法回溯。

方案：**历史数据全部落库**到 `theme-radar.db` 新表（开盘啦每日题材榜 + 龙一至龙五 + 当日行业指标）。入库由独立 CLI 脚本完成（支持 `-days N` 配置回溯天数），由用户通过 crontab/手工显式执行；服务进程不做自动调度或自动补抓。历史回放只读数据库。前端把【题材快照】改成日期选择器，进入只读历史回放模式。

## 2. 数据可回溯范围（按页面现有元素）

| 页面元素 | 历史来源 | 精度 | 说明 |
| --- | --- | --- | --- |
| 题材榜 Top10（排名/名称/强度/代码/当日涨跌幅） | 开盘啦 20 日矩阵 → 入库 | 精确 | 实测 20 日 × 10 行无缺格 |
| 历史上榜天数/趋势阶段 | 矩阵中该题材在所选日之前的上榜记录 → 入库 | 精确 | `history` 按所选日截断，口径同当日 |
| 龙一至龙五 | `getLongByPlate`（20 日）→ 入库 | 精确 | 空数组等同当日「无领涨股」 |
| 领涨股均涨幅、上涨广度、龙一涨跌 | 龙一至龙五 + 所选日历史 K 线 | 精确（同口径） | 后端按所选日 K 线计算 |
| 行业趋势题材（融合的另一半） | 入库时由腾讯行业板块日 K 计算并持久化 | 部分 | 存日/5日/20日涨幅与打分；行业上涨/下跌家数和领涨股缺失并标注 |
| 当日/5日强度（本地融合强度） | 不可直接回溯 | 降级 | 原算法依赖实时成分股行情和当前 5 日涨跌；历史改用现有评分公式，剔除实时强度项，只用排名/开盘啦强度/上榜持续性 |
| 板块成分股（东财映射补充池） | 当前东财映射成分 | 近似 | 开盘啦历史只有龙一至龙五，没有历史完整成分；存在成分漂移 |
| 个股价格/涨跌幅/成交额/近5日/领导力/可交易性/阶段 | 个股历史日 K 按所选日截断，前端重算 | 基本准确（当前池内） | K 线拉取窗口从 60 提到 120 根 |
| 题材指数 K 线 | 现有指数 + 按所选日截断 | 近似 | 同现有成分口径 |
| 个股全池排序/分页（全池领导力、当日涨幅、成交额、连板高度） | 依赖实时横截面 | 不可用 | 历史模式按来源顺序（龙一至龙五优先），隐藏/禁用排序 |

## 3. 方案结构

### 3.1 数据持久化（新增表，仅做加法迁移）

在 `theme-radar.db` 增加按交易日保存的历史表（`migrate()` 里 `CREATE TABLE IF NOT EXISTS`，不改已有表、不需要旧数据迁移）：

| 表 | 字段 | 类型 | 说明 |
| --- | --- | --- | --- |
| duanxianxia_theme_history | trade_date | TEXT PRIMARY KEY | 交易日 `YYYY-MM-DD` |
| duanxianxia_theme_history | fetched_at_ms | INTEGER | 最近一次入库时间 |
| duanxianxia_theme_history | complete | INTEGER | 1=题材榜、全部龙一至龙五、行业指标均已入库；0=残缺，脚本下次会重试 |
| duanxianxia_theme_history | payload_json | TEXT | 当日快照：10 个题材（排名/强度/涨跌幅/截断 history）、逐题材龙一至龙五、行业指标数组 |

- `payload_json` 中的行业指标只存推导后的日/5日/20日涨幅与打分（及可用字段），不存原始板块 K 线。
- 已 `complete=1` 的日期不重复请求上游；残缺行由脚本补齐并覆盖。
- 每个交易日 1 行，payload 约几十 KB，长期保留不设淘汰，便于后续历史分析。

### 3.2 入库脚本与时机（显式调用）

新增独立 Go 命令 `backend/cmd/theme-history-ingest`（参考现有 `cmd/theme-library-import` 风格），由用户 crontab 或手工执行；**服务进程不含调度器、启动不自动回填、请求时不自动补抓**。

参数：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `-days N` | 20 | 从最新交易日向前回溯 N 个交易日入库（1..20；上游只提供 20 日窗口，超过 20 报错） |
| `-date DATE` | 空 | 只重抓指定交易日 `YYYY-MM-DD`（忽略 `complete` 重新拉取并覆盖） |
| `-force` | false | 对 `-days` 选中的日期强制重抓（忽略 `complete`） |
| `-db PATH` | 同服务默认路径 | 未指定时按 `A_STOCK_THEME_RADAR_DB` → 用户配置目录 `theme-radar.db` 解析，与后端服务保持一致 |
| `-base-url URL` | 同服务默认 | 未指定时用 `A_STOCK_DUANXIANXIA_BASE_URL` 或默认短线侠域名 |
| `-concurrency N` | 4 | 龙一至龙五 / 行业板块 K 线并发上限 |

执行流程（幂等）：

1. 调一次 `getPlateRotatData` 拿 20 日矩阵，取最新 N 个交易日；
2. 读 `duanxianxia_theme_history`，跳过 `complete=1` 的日期，得到缺失/残缺的目标日期；
3. 龙一至龙五：汇总目标日期涉及的题材代码，每个题材调一次 `getLongByPlate`（一次返回 20 日），填充对应日期；某日期缺失条目或请求失败则保持残缺；
4. 行业指标：调腾讯行业板块列表（`IndustryMomentum` limit 150）+ 各板块日 K（`newfqkline`，取 60 根覆盖 20 日窗口），按收盘价推导每个目标日期的日/5日/20日涨幅与 `tencentIndustryScore` 打分，仅声明这些可用字段；
5. 按日期事务 upsert 历史表；题材、版本、龙一至龙五、行业指标全部成功才算 `complete=1`，否则写残缺行 `complete=0` 供下次重试；
6. 强制重抓（`-date` 或 `-force`）失败时，不会用残缺结果覆盖原有 `complete=1` 行，保留旧数据并在汇总中报错；
7. 输出汇总（目标/跳过/成功/残缺日期与失败原因），存在失败时退出码非 0。

crontab 建议：收盘后每天执行一次 `-days 20` 即可（已完整日期自动跳过，同时补齐之前失败的日期）；首次上线可手工执行一次回填最近 20 日（约 70 个题材的 `getLongByPlate` + 124 个板块 K 线，受并发上限约束）。

### 3.3 后端读取与接口

- **历史总览**：`RadarProvider.HistoricalOverviews(ctx, tradeDate)` 只读 `duanxianxia_theme_history` 当日行，复用现有 `buildKaipanlaRadarOverviews`、`buildIndustryRadarOverviews`、`mergeRadarOverviews` 构造 `ThemeOverview`：
  - 开盘啦侧：入库的主题/截断 history/龙一至龙五；领涨股涨跌用所选日 K 线计算；不带实时 strength → 现有加权公式自动剔除实时强度项；
  - 行业侧：入库的行业指标（`AvailableFields` 只含日/5日/20日涨幅，广度/领涨股缺失自动降级）；
  - `meta.trade_date = 所选日`、`meta.snapshot_id = kpl-hist-<date>`、`meta.fallback_reason` 列出降级项；
  - 库中无该日期 → 返回明确错误（提示尚未入库）；有残缺行 → 可用部分字段展示并在 `meta` 标注降级。
- **历史快照**：`Service.SnapshotByID` 识别 `kpl-hist-<YYYY-MM-DD>`，由历史表该日行构造 `Snapshot`，不访问上游；`BuildSnapshot` / `BuildLeaders` 对历史快照跳过实时行情和当前涨停池，避免把今天数据混入历史日。
- **接口**：
  - `GET /api/v1/themes/overview`：实时 progressive 不变；响应（含 `ThemeProgress`）增加 `trade_dates`（从历史表取最近 20 个已入库交易日）；
  - `GET /api/v1/themes/overview?trade_date=YYYY-MM-DD`：只读、同步、不走 progressive；返回 `{data, meta, trade_dates}`；库中无数据时返回明确错误；
  - `GET /api/v1/themes/screen`、`GET /api/v1/themes/index` 复用现有参数，`snapshot_id=kpl-hist-<date>` 由历史表解析；历史快照跳过实时行情、当前涨停池补水和全池排序，按来源顺序返回。

### 3.4 前端

- 【题材快照】改为日期下拉（`trade_dates`，最多 20 个交易日，最新一项为默认实时；历史表为空时只有实时项）；选择历史日期进入只读回放（「历史回放」标记 + 口径提示），切回最新恢复实时 progressive 轮询。
- `useThemeOverview` 增加 `tradeDate`：最新日期走原 progressive；历史日期一次性 GET，不轮询。
- 历史模式：关闭 WebSocket 实时行情与 `liveQuotes` 合并；`useThemeKLines` 取 `limit=120` 并在传给 `buildThemeStocks` 前截断到所选日（指标、日 K、近 5 日按当日重算）；个股价格/涨跌幅用所选日 K 线覆盖后端值；`ThemeIndexPanel` 的指数序列截断到所选日。
- 历史模式隐藏/禁用排序下拉（默认来源顺序）；「刷新全部数据」只重取当前历史日，不推进实时刷新闸门。

### 3.5 数据流

```mermaid
flowchart LR
    CRON[crontab / 手工执行] --> CLI[theme-history-ingest -days N]
    UP[短线侠/开盘啦] -->|20日矩阵 + getLongByPlate| CLI
    TX[腾讯行业板块日K] -->|行业日/5/20日涨幅| CLI
    CLI -->|upsert 按交易日| DB[(theme-radar.db duanxianxia_theme_history)]
    FE[趋势题材前端] -->|overview?trade_date=D| API[httpapi 后端]
    API -->|只读| DB
    DB --> Radar[RadarProvider.HistoricalOverviews]
    API -->|screen/index?snapshot_id=kpl-hist-D| FE
    FE -->|kline limit=120 前端截断到 D| API
```

## 4. 关键决策

1. 历史数据持久化到 `theme-radar.db` 新表 `duanxianxia_theme_history`，每个交易日 1 行，长期保留，不依赖本地快照保留策略（现有 `duanxianxia_snapshots` 只留 16 个交易日且只有当天有完整信息）。
2. 入库由独立 CLI 脚本 `theme-history-ingest -days N` 显式执行，用户可用 crontab 定时；服务进程不自动调度、不自动补抓历史数据。
3. 历史回放只读数据库；库中缺失时返回明确错误，不在请求时访问上游；不占 5 分钟刷新闸门、不覆盖实时总览缓存与实时进度。
4. 龙一至龙五入库取全 10 个题材（回填时按题材去重，70 个题材内各一次 `getLongByPlate` 覆盖 20 日）。
5. 行业历史指标在入库时由腾讯板块日 K 派生并持久化（日/5日/20日涨幅 + 打分），不存原始板块 K 线。
6. 只入库已收盘交易日（`trade_date` 来自上游矩阵且小于当前上海日期，或当天已过 15:30）；当天实时数据仍走现有实时链路。
7. 历史模式复用现有评分/融合公式，输入缺失时自动降级，不另造历史口径；降级项通过 `meta.fallback_reason` 与前端提示明示。
8. 个股层仍用「当前映射成分 + 按日截断 K 线」近似，不做全池历史重排与排序——控制复杂度与请求量。

## 5. 风险与取舍

- 上游硬限制 20 个交易日：`-days` 最大 20；之后靠脚本定期运行逐日累积，可突破 20 日窗口，但超出窗口且未入库的日子无法补回。
- 脚本首次运行请求量较大（约 70 个 `getLongByPlate` + 124 个板块 K 线），已限并发；失败日期以 `complete=0` 留存，重复执行自动补齐；用户需在 crontab 中配置执行。
- 未配置 crontab 时只有手工执行过的日期可查；前端历史列表为空时只显示实时模式。
- 历史模式与实时模式的「当日/5日强度」「行业广度」数值不可直接对比，需要界面明确标注口径。
- 当前映射成分为近似，存在成分漂移；停牌/新股 K 线不足沿用现有提示规则。
- 必须防止历史快照路径误用实时行情/涨停池，需要专门测试覆盖 `kpl-hist-*` 不访问实时源。
- 数据库体积：每交易日约几十 KB，长期积累量很小，不自动删除。

## 6. 已确认口径

1. 历史日期保留行业融合：腾讯板块日 K 重建并入库日/5日/20日涨幅，广度与领涨股缺失并标注。
2. 历史「当日/5日强度」降级为排名 + 开盘啦强度 + 上榜持续性公式，不用成分股历史 K 线重算实时强度项。
3. 历史个股梯队采用「当前映射成分 + 来源顺序 + 本页 K 线按日重算指标」，不支持全池排序。
4. 入库改为独立 CLI 脚本 + `-days N` 参数，由用户 crontab 显式执行；服务不自动异步/定时调用；龙一至龙五入全 10 个题材。

## 7. 实施范围

- 入库脚本：`backend/cmd/theme-history-ingest/`（参数解析、调用入库逻辑、汇总输出/退出码）及配套单元测试。
- 后端：`internal/providers/duanxianxia/`（轮动矩阵解析、龙一至龙五 20 日拉取、历史表读写与幂等入库、历史快照解析）、`internal/providers/tencent/`（行业板块日 K）、`internal/sector/`（HistoricalOverviews、历史快照/行业重建）、`internal/httpapi/`（overview `trade_date`/`trade_dates`、screen/index 历史快照路径、历史降级）。
- 前端：`App.tsx`、`lib/use-theme-overview.ts`、`lib/use-theme-constituents.ts`、`lib/use-theme-klines.ts`、`components/ThemeIndexPanel.tsx`、`lib/backend.ts` 及对应测试/样式。
- 文档：`backend/docs/data-sources.md` 补充 20 日矩阵、历史表与入库脚本口径；保留本设计文档。
- 不包含：历史涨停池/连板雷达、历史成分股名单与历史行业领涨股的精确还原、历史全池排序、原始行业板块 K 线长期归档。
