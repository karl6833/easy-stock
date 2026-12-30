#!/usr/bin/env node
// Linux Web 部署「市场与盯盘」关键接口烟雾测试（只读，无第三方依赖）。
//
// 用法：
//   node scripts/smoke-web-market-monitor.mjs --base http://127.0.0.1:20081
//   node scripts/smoke-web-market-monitor.mjs --base https://stock.example.com --token "$A_STOCK_TOKEN"
//   node scripts/smoke-web-market-monitor.mjs --base http://127.0.0.1:20073 --expect-bridge
//
// 选项：
//   --base URL        被测站点地址（默认 A_STOCK_SMOKE_BASE_URL 或 http://127.0.0.1:20081）
//   --token TOKEN     API Token（默认 A_STOCK_TOKEN）；同时用于 Authorization 与 SSE/WS query
//   --timeout MS      单个 HTTP 请求超时（默认 30000）
//   --expect-bridge   要求资金流向分时/价格分时走东财上游，不能降级到 local:sector-flow-samples
//   --strict          WARN 也视为失败（退出码 1）
//   --group a,b       只跑指定分组（基础/行情总览/短线题材/监控中心/推送）
import process from 'node:process';

function usage() {
  console.log(`用法: node scripts/smoke-web-market-monitor.mjs [选项]

选项:
  --base URL        被测站点地址（默认 A_STOCK_SMOKE_BASE_URL 或 http://127.0.0.1:20081）
  --token TOKEN     API Token（默认 A_STOCK_TOKEN）
  --timeout MS      单个 HTTP 请求超时毫秒（默认 30000）
  --expect-bridge   要求东财分时资金/价格不降级到本地采样
  --strict          WARN 也视为失败
  --group a,b       只跑指定分组（基础/行情总览/短线题材/监控中心/推送）
  --help            显示帮助`);
}

function parseArgs(argv) {
  const options = {
    base: (process.env.A_STOCK_SMOKE_BASE_URL || 'http://127.0.0.1:20081').replace(/\/+$/, ''),
    token: process.env.A_STOCK_TOKEN || '',
    timeout: Number(process.env.A_STOCK_SMOKE_TIMEOUT_MS || 30_000),
    expectBridge: process.env.A_STOCK_SMOKE_EXPECT_BRIDGE === '1',
    strict: false,
    groups: null,
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    const take = () => {
      if (i + 1 >= argv.length) throw new Error(`缺少参数值: ${arg}`);
      i += 1;
      return argv[i];
    };
    if (arg === '--help' || arg === '-h') {
      usage();
      process.exit(0);
    } else if (arg === '--base') {
      options.base = take().replace(/\/+$/, '');
    } else if (arg.startsWith('--base=')) {
      options.base = arg.slice('--base='.length).replace(/\/+$/, '');
    } else if (arg === '--token') {
      options.token = take();
    } else if (arg.startsWith('--token=')) {
      options.token = arg.slice('--token='.length);
    } else if (arg === '--timeout') {
      options.timeout = Number(take());
    } else if (arg.startsWith('--timeout=')) {
      options.timeout = Number(arg.slice('--timeout='.length));
    } else if (arg === '--expect-bridge') {
      options.expectBridge = true;
    } else if (arg === '--strict') {
      options.strict = true;
    } else if (arg === '--group') {
      options.groups = take().split(',').map((item) => item.trim()).filter(Boolean);
    } else if (arg.startsWith('--group=')) {
      options.groups = arg.slice('--group='.length).split(',').map((item) => item.trim()).filter(Boolean);
    } else {
      throw new Error(`未知参数: ${arg}`);
    }
  }
  if (!Number.isFinite(options.timeout) || options.timeout <= 0) throw new Error('--timeout 必须是正数');
  if (!options.base) throw new Error('--base 不能为空');
  return options;
}

function authHeaders(options, extra = {}) {
  const headers = { Accept: 'application/json', ...extra };
  if (options.token) headers.Authorization = `Bearer ${options.token}`;
  return headers;
}

function endpointURL(options, path, extraQuery = {}) {
  const url = new URL(path, `${options.base}/`);
  for (const [key, value] of Object.entries(extraQuery)) url.searchParams.set(key, value);
  return url;
}

function countSummary(payload) {
  if (Array.isArray(payload?.data)) return `${payload.data.length} 条`;
  if (Array.isArray(payload?.sources)) return `${payload.sources.length} 个数据源`;
  if (Array.isArray(payload?.items)) return `${payload.items.length} 条`;
  if (payload?.data && typeof payload.data === 'object') {
    const keys = Object.keys(payload.data);
    if (keys.length) return `字段 ${keys.slice(0, 4).join(',')}${keys.length > 4 ? '…' : ''}`;
  }
  return '';
}

function metaSummary(payload) {
  const meta = payload?.meta || payload?.data?.meta;
  if (!meta || typeof meta !== 'object') return '';
  const parts = [];
  if (meta.source) parts.push(`source=${meta.source}`);
  if (meta.stale) parts.push('stale=true');
  if (meta.fallback_reason) parts.push(`fallback=${String(meta.fallback_reason).slice(0, 80)}`);
  return parts.join(' ');
}

function bridgeMetaVerdict(payload, expectBridge) {
  const meta = payload?.meta || payload?.data?.meta;
  const source = String(meta?.source || '');
  if (!source) return { status: 'WARN', note: '缺少 meta.source' };
  if (source.includes('local:sector-flow-samples')) {
    if (expectBridge) return { status: 'FAIL', note: `已降级到本地采样 (${source})` };
    return { status: 'WARN', note: `已降级到本地采样 (${source})` };
  }
  if (expectBridge && !source.includes('eastmoney')) {
    return { status: 'FAIL', note: `期望东财上游，实际 source=${source}` };
  }
  return null;
}

async function runHttpCheck(options, check) {
  const startedAt = Date.now();
  try {
    const url = endpointURL(options, check.path);
    const response = await fetch(url, {
      headers: authHeaders(options),
      signal: AbortSignal.timeout(options.timeout),
    });
    const text = await response.text();
    let payload = null;
    try {
      payload = text ? JSON.parse(text) : null;
    } catch {
      // 非 JSON 错误页保留原文摘要。
    }
    const duration = Date.now() - startedAt;
    if (!response.ok) {
      const error = payload?.error || text.slice(0, 160) || `HTTP ${response.status}`;
      return { ...check, status: 'FAIL', http: response.status, duration, detail: error };
    }
    let status = 'PASS';
    let note = '';
    if (typeof check.validate === 'function') {
      const verdict = check.validate(payload, options);
      if (verdict) {
        status = verdict.status || 'WARN';
        note = verdict.note || '';
      }
    }
    if (check.bridge) {
      const verdict = bridgeMetaVerdict(payload, options.expectBridge);
      if (verdict && verdict.status === 'FAIL') {
        status = 'FAIL';
        note = verdict.note;
      } else if (verdict && status === 'PASS') {
        status = verdict.status;
        note = verdict.note;
      }
    }
    const summary = [countSummary(payload), metaSummary(payload)].filter(Boolean).join(' ');
    return { ...check, status, http: response.status, duration, detail: [summary, note].filter(Boolean).join(' ') };
  } catch (error) {
    const message = error?.name === 'TimeoutError' || error?.name === 'AbortError'
      ? `超时(${options.timeout}ms)`
      : error?.message || String(error);
    return { ...check, status: 'FAIL', http: 0, duration: Date.now() - startedAt, detail: message };
  }
}

async function runSSECheck(options, check) {
  const startedAt = Date.now();
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), Math.min(options.timeout, 15_000));
  try {
    const url = endpointURL(options, check.path, {
      // 只订阅一只标的，避免全市场首帧过大影响烟雾测试。
      symbols: '600519.SH',
      ...(options.token ? { token: options.token } : {}),
    });
    const response = await fetch(url, {
      headers: authHeaders(options, { Accept: 'text/event-stream' }),
      signal: controller.signal,
    });
    if (!response.ok) {
      return { ...check, status: 'FAIL', http: response.status, duration: Date.now() - startedAt, detail: `HTTP ${response.status}` };
    }
    const reader = response.body?.getReader();
    if (!reader) throw new Error('响应没有可读流');
    const decoder = new TextDecoder();
    let buffer = '';
    let frame = null;
    while (!frame) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const match = buffer.match(/data:\s*(\{.*?\})\s*(?:\n\n|$)/s);
      if (match) frame = JSON.parse(match[1]);
      if (buffer.length > 256 * 1024) throw new Error('SSE 首帧过大');
    }
    await reader.cancel().catch(() => {});
    if (!frame) throw new Error('未收到 SSE data 帧');
    const snapshot = frame.status?.snapshot_source ? ` snapshot_source=${frame.status.snapshot_source}` : '';
    const count = Array.isArray(frame.ticks) ? frame.ticks.length : 0;
    return { ...check, status: 'PASS', http: response.status, duration: Date.now() - startedAt, detail: `ticks=${count}${snapshot}` };
  } catch (error) {
    const message = error?.name === 'AbortError' ? '等待首帧超时' : error?.message || String(error);
    return { ...check, status: 'FAIL', http: 0, duration: Date.now() - startedAt, detail: message };
  } finally {
    clearTimeout(timeout);
  }
}

async function runWebSocketCheck(options, check) {
  const startedAt = Date.now();
  if (typeof WebSocket !== 'function') {
    return { ...check, status: 'WARN', http: 0, duration: 0, detail: '当前 Node 没有全局 WebSocket，跳过' };
  }
  return await new Promise((resolve) => {
    let settled = false;
    let socket;
    const finish = (result) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      try { socket?.close(); } catch { /* ignore */ }
      resolve({ ...check, ...result, duration: Date.now() - startedAt });
    };
    const timer = setTimeout(() => finish({ status: 'FAIL', http: 0, detail: '等待 WebSocket 行情帧超时' }), Math.min(options.timeout, 15_000));
    try {
      const url = endpointURL(options, check.path, { symbols: '600519.SH', interval_ms: '3000', ...(options.token ? { token: options.token } : {}) });
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
      socket = new WebSocket(url.toString());
      socket.addEventListener('message', (event) => {
        try {
          const message = JSON.parse(String(event.data));
          if (message.type === 'quotes') {
            finish({ status: 'PASS', http: 101, detail: `quotes=${Array.isArray(message.quotes) ? message.quotes.length : 0}` });
          } else if (message.type === 'error') {
            finish({ status: 'FAIL', http: 101, detail: `行情流返回 error: ${message.error || 'unknown'}` });
          }
        } catch {
          finish({ status: 'FAIL', http: 101, detail: 'WebSocket 帧不是合法 JSON' });
        }
      });
      socket.addEventListener('error', () => finish({ status: 'FAIL', http: 0, detail: 'WebSocket 连接失败' }));
    } catch (error) {
      finish({ status: 'FAIL', http: 0, detail: error?.message || String(error) });
    }
  });
}

function sourceHealthVerdict(payload) {
  const sources = Array.isArray(payload?.sources) ? payload.sources : [];
  if (!sources.length) return { status: 'WARN', note: 'sources 为空' };
  const enabled = sources.filter((item) => item.enabled !== false);
  const unhealthy = enabled.filter((item) => item.status && item.status !== 'healthy');
  if (unhealthy.length) {
    return {
      status: 'WARN',
      note: `非健康: ${unhealthy.map((item) => `${item.name || item.id}=${item.status}`).join(', ')}`,
    };
  }
  return { status: 'PASS', note: `enabled=${enabled.length} 全部 healthy` };
}

const CHECKS = [
  // 基础
  { group: '基础', name: '后端健康', path: '/api/health', validate: (p) => (p?.ok === true ? null : { status: 'FAIL', note: 'ok != true' }) },
  { group: '基础', name: '数据源健康', path: '/api/v1/sources', validate: sourceHealthVerdict },

  // 行情总览
  { group: '行情总览', name: '实时行情', path: '/api/v1/quotes/realtime?symbols=600519.SH,000001.SZ' },
  { group: '行情总览', name: '日 K 线', path: '/api/v1/quotes/kline?symbol=600519.SH&period=day&limit=5' },
  { group: '行情总览', name: '市场快讯', path: '/api/v1/market/news?source=cls&limit=5' },
  { group: '行情总览', name: '核心指数', path: '/api/v1/market/indexes?scope=core' },
  { group: '行情总览', name: '指数走势', path: '/api/v1/market/index-series?id=sse&period=day&limit=5' },
  { group: '行情总览', name: '行业趋势强度', path: '/api/v1/market/industries?limit=10' },
  { group: '行情总览', name: '行业资金流', path: '/api/v1/market/flows?dimension=industry&sort=net&limit=10' },
  { group: '行情总览', name: '题材概念资金流', path: '/api/v1/market/flows?dimension=theme&sort=net&limit=10' },
  { group: '行情总览', name: '个股资金流', path: '/api/v1/market/flows?dimension=stock&sort=net&limit=10' },
  { group: '行情总览', name: '板块资金榜', path: '/api/v1/market/sector-flows?dimension=concept&limit=10' },
  { group: '行情总览', name: '板块分时资金（东财桥）', path: '/api/v1/market/sector-flow-intraday?codes=BK0429', bridge: true },
  { group: '行情总览', name: '板块分时价格（东财桥）', path: '/api/v1/market/sector-price-intraday?codes=BK0429', bridge: true },
  { group: '行情总览', name: '两融余额', path: '/api/v1/market/margin-balance?limit=5' },
  { group: '行情总览', name: '龙虎榜', path: '/api/v1/market/billboard?limit=10' },
  { group: '行情总览', name: '机构多空单趋势', path: '/api/v1/market/futures-position?variety=IF&limit=5' },
  { group: '行情总览', name: '机构多空单共识', path: '/api/v1/market/futures-consensus' },
  { group: '行情总览', name: '题材库列表', path: '/api/v1/market/theme-library' },

  // 趋势题材 / 短线连板
  { group: '短线题材', name: '题材总览', path: '/api/v1/themes/overview' },
  { group: '短线题材', name: '题材筛选', path: '/api/v1/themes/screen?theme=semiconductor_materials&page=1&page_size=5' },
  { group: '短线题材', name: '题材产业地图', path: '/api/v1/sector-map?theme=semiconductor_materials' },
  { group: '短线题材', name: '涨停连板梯队', path: '/api/v1/short-term/limit-up-ladder' },
  { group: '短线题材', name: '市场情绪历史', path: '/api/v1/short-term/emotion-history' },

  // 监控中心
  { group: '监控中心', name: '监控总览', path: '/api/v1/monitor/overview' },
  { group: '监控中心', name: '作用域标的', path: '/api/v1/monitor/targets' },
  { group: '监控中心', name: '关注仓', path: '/api/v1/monitor/watchlist' },
  { group: '监控中心', name: '监控规则', path: '/api/v1/monitor/rules' },
  { group: '监控中心', name: '触发事件', path: '/api/v1/monitor/events?limit=10' },
  { group: '监控中心', name: '异动预警', path: '/api/v1/monitor/abnormal?limit=10' },
  { group: '监控中心', name: '智能雷达', path: '/api/v1/monitor/radar' },
  { group: '监控中心', name: '监控板块选项', path: '/api/v1/monitor/sectors' },
  { group: '监控中心', name: '标的搜索', path: '/api/v1/monitor/stock-suggest?q=600519' },
  { group: '监控中心', name: '监控设置', path: '/api/v1/monitor/settings' },

  // 推送
  { group: '推送', name: '监控 SSE 首帧', path: '/api/v1/monitor/stream', runner: runSSECheck },
  { group: '推送', name: '行情 WebSocket 首帧', path: '/api/v1/ws/stream', runner: runWebSocketCheck },
];

async function main() {
  const options = parseArgs(process.argv.slice(2));
  const selected = CHECKS.filter((check) => !options.groups || options.groups.includes(check.group));
  if (!selected.length) {
    throw new Error(`没有匹配的分组: ${options.groups?.join(',')}`);
  }
  console.log(`[smoke] base=${options.base} timeout=${options.timeout}ms expect_bridge=${options.expectBridge}`);
  const results = [];
  for (const check of selected) {
    const result = check.runner
      ? await check.runner(options, check)
      : await runHttpCheck(options, check);
    results.push(result);
    const status = result.status.padEnd(4);
    const http = String(result.http || '-').padStart(3);
    console.log(`[${status}] ${result.group} / ${result.name} http=${http} ${result.duration}ms${result.detail ? ` ${result.detail}` : ''}`);
  }
  const failures = results.filter((item) => item.status === 'FAIL');
  const warnings = results.filter((item) => item.status === 'WARN');
  console.log(`\n[smoke] 共 ${results.length} 项：PASS ${results.length - failures.length - warnings.length}，WARN ${warnings.length}，FAIL ${failures.length}`);
  const exitCode = failures.length || (options.strict && warnings.length) ? 1 : 0;
  // 显式退出，避免 Node 的 keep-alive HTTP/WebSocket 句柄在输出结束后继续挂住进程。
  process.exit(exitCode);
}

main().catch((error) => {
  console.error(`[smoke] ${error?.message || error}`);
  process.exit(1);
});
