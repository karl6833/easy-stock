const assert = require('node:assert/strict');
const net = require('node:net');
const test = require('node:test');

const {
  parseBridgeServiceConfig,
  requireBridgeTokens,
  startBridgeService,
} = require('../eastmoney-bridge-service.cjs');

function freePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      const port = typeof address === 'object' && address ? address.port : 0;
      server.close(() => resolve(port));
    });
  });
}

test('bridge service config uses fixed defaults and validates env', () => {
  const defaults = parseBridgeServiceConfig({});
  assert.equal(defaults.push2.port, 20091);
  assert.equal(defaults.session.port, 20092);
  assert.equal(defaults.push2.token, '');
  assert.equal(defaults.session.token, '');
  assert.equal(defaults.disableGpu, true);
  assert.match(defaults.userData, /easy-stock-electron-bridge$/);

  const custom = parseBridgeServiceConfig({
    A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT: '21091',
    A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT: '21092',
    A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN: ' push2-token ',
    A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN: ' session-token ',
    A_STOCK_ELECTRON_USER_DATA: '/var/lib/easy-stock/electron-bridge',
    A_STOCK_ELECTRON_DISABLE_GPU: '1',
    A_STOCK_ELECTRON_DISABLE_DEV_SHM: '1',
  });
  assert.deepEqual(custom, {
    push2: { port: 21091, token: 'push2-token' },
    session: { port: 21092, token: 'session-token' },
    userData: '/var/lib/easy-stock/electron-bridge',
    disableGpu: true,
    disableDevShm: true,
  });

  assert.equal(parseBridgeServiceConfig({ A_STOCK_ELECTRON_DISABLE_GPU: '0' }).disableGpu, false);

  assert.throws(
    () => parseBridgeServiceConfig({
      A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT: '20091',
      A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT: '20091',
    }),
    /端口不能相同/,
  );
  assert.throws(
    () => parseBridgeServiceConfig({ A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT: 'abc' }),
    /无效/,
  );
  assert.throws(
    () => parseBridgeServiceConfig({ A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT: '0' }),
    /无效/,
  );
});

test('bridge service requires both bearer tokens', () => {
  const config = parseBridgeServiceConfig({});
  assert.throws(() => requireBridgeTokens(config), /PUSH2_BRIDGE_TOKEN/);
  config.push2.token = 'push2';
  assert.throws(() => requireBridgeTokens(config), /SESSION_BRIDGE_TOKEN/);
  config.session.token = 'session';
  assert.doesNotThrow(() => requireBridgeTokens(config));
});

test('bridge service starts both bridges on fixed ports and closes cleanly', async (t) => {
  const [push2Port, sessionPort] = await Promise.all([freePort(), freePort()]);
  const seen = [];
  const logs = [];
  const service = await startBridgeService({
    env: {
      A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT: String(push2Port),
      A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT: String(sessionPort),
      A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN: 'push2-secret',
      A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN: 'session-secret',
    },
    logger: { warn: (message) => logs.push(message) },
    acquire: async ({ refresh }) => {
      seen.push(`session:${refresh}`);
      return { name: 'nid18', value: 'cookie-value', expires_at: '2099-01-01T00:00:00.000Z' };
    },
    request: async (input) => {
      seen.push(`push2:${input.url}`);
      return { status: 200, contentType: 'application/json', body: Buffer.from('{"rc":0,"data":{}}') };
    },
  });
  t.after(() => service.close());

  assert.equal(service.push2.baseURL, `http://127.0.0.1:${push2Port}`);
  assert.equal(service.session.baseURL, `http://127.0.0.1:${sessionPort}`);
  assert.equal(service.push2.token, 'push2-secret');
  assert.equal(service.session.token, 'session-secret');

  const sessionResponse = await fetch(`${service.session.baseURL}/v1/eastmoney/session`, {
    headers: { 'X-A-Stock-Browser-Token': 'session-secret' },
  });
  assert.equal(sessionResponse.status, 200);
  assert.equal((await sessionResponse.json()).data.cookie, 'nid18=cookie-value');

  const target = 'https://push2.eastmoney.com/api/qt/clist/get?pn=1';
  const push2Response = await fetch(
    `${service.push2.baseURL}/v1/eastmoney/push2?url=${encodeURIComponent(target)}`,
    { headers: { 'X-A-Stock-Browser-Token': 'push2-secret' } },
  );
  assert.equal(push2Response.status, 200);
  assert.equal((await push2Response.json()).data.status, 200);
  assert.ok(seen.includes(`push2:${target}`));
  assert.ok(!logs.some((line) => line.includes('secret')));

  await service.close();
});

test('bridge service rejects missing tokens before opening ports', async () => {
  const [push2Port, sessionPort] = await Promise.all([freePort(), freePort()]);
  await assert.rejects(
    () => startBridgeService({
      env: {
        A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT: String(push2Port),
        A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT: String(sessionPort),
      },
      logger: { warn() {} },
      acquire: async () => ({ name: 'nid18', value: 'x' }),
      request: async () => ({ status: 200, body: '{}' }),
    }),
    /PUSH2_BRIDGE_TOKEN/,
  );
});
