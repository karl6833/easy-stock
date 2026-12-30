// 最小 Electron 东财桥接服务：供 Linux + Xvfb 的 Web 部署使用。
//
// 只启动 push2 转发桥与会话（nid18）桥，不加载桌面窗口、更新器或其他浏览器桥。
// 后端通过 A_STOCK_EASTMONEY_*_BRIDGE_URL/TOKEN 接入（见 deploy/easy-stock.env.example）。
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createEastmoneyPush2Bridge } = require('./eastmoney-push2-bridge.cjs');
const { createEastmoneySessionBridge } = require('./eastmoney-session-bridge.cjs');

const DEFAULT_PUSH2_PORT = 20091;
const DEFAULT_SESSION_PORT = 20092;

function parsePort(raw, fallback, name) {
  const text = raw === undefined || raw === null ? '' : String(raw).trim();
  if (!text) return fallback;
  const parsed = Number(text);
  if (!Number.isInteger(parsed) || parsed < 1 || parsed > 65535) {
    throw new Error(`${name} 无效: ${text}`);
  }
  return parsed;
}

function parseBridgeServiceConfig(env = process.env) {
  const push2Port = parsePort(
    env.A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT,
    DEFAULT_PUSH2_PORT,
    'A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT',
  );
  const sessionPort = parsePort(
    env.A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT,
    DEFAULT_SESSION_PORT,
    'A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT',
  );
  if (push2Port === sessionPort) {
    throw new Error('push2 与会话桥接端口不能相同');
  }
  return {
    push2: {
      port: push2Port,
      token: String(env.A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN || '').trim(),
    },
    session: {
      port: sessionPort,
      token: String(env.A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN || '').trim(),
    },
    userData: String(env.A_STOCK_ELECTRON_USER_DATA || '').trim()
      || path.join(os.homedir(), '.config', 'easy-stock-electron-bridge'),
    // Xvfb 没有硬件 GPU，默认关闭硬件加速避免 GPU 进程初始化失败；需要 GPU 时设 0。
    disableGpu: env.A_STOCK_ELECTRON_DISABLE_GPU !== '0',
    disableDevShm: env.A_STOCK_ELECTRON_DISABLE_DEV_SHM === '1',
  };
}

function requireBridgeTokens(config) {
  if (!config.push2.token) {
    throw new Error('缺少 A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN');
  }
  if (!config.session.token) {
    throw new Error('缺少 A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN');
  }
}

function scopedLogger(logger, scope) {
  return {
    warn(message) {
      const write = logger?.warn || logger?.log || (() => {});
      write.call(logger, `[eastmoney-bridge:${scope}] ${message}`);
    },
  };
}

async function startBridgeService({
  BrowserWindow,
  session,
  env = process.env,
  logger = console,
  request,
  acquire,
} = {}) {
  const config = parseBridgeServiceConfig(env);
  requireBridgeTokens(config);
  const sessionBridge = createEastmoneySessionBridge({
    BrowserWindow,
    acquire,
    logger: scopedLogger(logger, 'session'),
    port: config.session.port,
    token: config.session.token,
  });
  const push2Bridge = createEastmoneyPush2Bridge({
    request,
    session,
    logger: scopedLogger(logger, 'push2'),
    port: config.push2.port,
    token: config.push2.token,
  });
  try {
    const sessionStarted = await sessionBridge.start();
    const push2Started = await push2Bridge.start();
    return {
      config,
      push2: push2Started,
      session: sessionStarted,
      async close() {
        await Promise.allSettled([push2Bridge.close(), sessionBridge.close()]);
      },
    };
  } catch (error) {
    await Promise.allSettled([push2Bridge.close(), sessionBridge.close()]);
    throw error;
  }
}

function configureElectronApp(app, config) {
  app.setName('easy-stock');
  if (config.disableGpu) app.disableHardwareAcceleration();
  if (config.disableDevShm) app.commandLine.appendSwitch('disable-dev-shm-usage');
  fs.mkdirSync(config.userData, { recursive: true });
  app.setPath('userData', config.userData);
}

function log(message) {
  process.stdout.write(`[eastmoney-bridge] ${message}\n`);
}

function logError(message) {
  process.stderr.write(`[eastmoney-bridge] ${message}\n`);
}

async function run() {
  log(`starting pid=${process.pid} electron=${process.versions.electron || 'unknown'}`);
  const { app, BrowserWindow, session } = require('electron');
  const config = parseBridgeServiceConfig(process.env);
  requireBridgeTokens(config);
  log(`config push2_port=${config.push2.port} session_port=${config.session.port} disable_gpu=${config.disableGpu}`);
  configureElectronApp(app, config);
  log(`user_data=${config.userData}`);
  // 会话桥会临时创建/销毁隐藏窗口；没有窗口时服务必须继续驻留。
  app.on('window-all-closed', () => {});
  app.on('render-process-gone', (_event, _webContents, details) => {
    logError(`render process gone: ${details?.reason || 'unknown'}`);
  });
  let service;
  app.whenReady()
    .then(async () => {
      log('app ready, starting bridges');
      service = await startBridgeService({
        BrowserWindow,
        session: session.defaultSession,
        env: process.env,
        logger: console,
      });
      log(`ready push2=${service.push2.baseURL} session=${service.session.baseURL}`);
    })
    .catch((error) => {
      logError(`start failed: ${error?.stack || error?.message || error}`);
      app.exit(1);
    });
  const shutdown = async (signal) => {
    log(`received ${signal}, closing`);
    try {
      await service?.close();
    } finally {
      app.quit();
    }
  };
  process.once('SIGINT', () => { void shutdown('SIGINT'); });
  process.once('SIGTERM', () => { void shutdown('SIGTERM'); });
}

// Electron 主进程里 require.main 在某些启动方式下不一定是本模块，因此同时检查 process.versions.electron；
// Node 测试 require 本模块时不会触发自动启动。
if (require.main === module || process.versions.electron) {
  process.on('uncaughtException', (error) => {
    logError(`uncaught exception: ${error?.stack || error?.message || error}`);
    process.exit(1);
  });
  process.on('unhandledRejection', (error) => {
    logError(`unhandled rejection: ${error?.stack || error?.message || error}`);
    process.exit(1);
  });
  run().catch((error) => {
    logError(`fatal: ${error?.stack || error?.message || error}`);
    process.exit(1);
  });
}

module.exports = {
  parseBridgeServiceConfig,
  requireBridgeTokens,
  startBridgeService,
};
