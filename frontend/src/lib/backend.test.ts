import { afterEach, describe, expect, it, vi } from 'vitest';
import { buildStreamUrl, requestJSON, resolveBackendConfig, resolveBackendOrigin } from './backend';

afterEach(() => {
	vi.restoreAllMocks();
});

describe('backend configuration', () => {
  it('prefers Electron bridge configuration', async () => {
    const config = await resolveBackendConfig({
      bridge: {
        getBackendConfig: async () => ({
          backendUrl: 'http://127.0.0.1:20001',
          token: 'desktop-token',
        }),
      },
      env: { VITE_A_STOCK_BACKEND_URL: 'http://127.0.0.1:20081' },
    });

    expect(config).toEqual({
      backendUrl: 'http://127.0.0.1:20001',
      token: 'desktop-token',
    });
  });

  it('falls back to Vite development environment', async () => {
    const config = await resolveBackendConfig({
      env: { VITE_A_STOCK_BACKEND_URL: 'http://127.0.0.1:20081' },
    });

    expect(config).toEqual({
      backendUrl: 'http://127.0.0.1:20081',
      token: '',
    });
  });

  it('defaults to same-origin relative backend when no env is configured', async () => {
    const config = await resolveBackendConfig({ env: {} });
    expect(config).toEqual({ backendUrl: '', token: '' });
  });

  it('builds websocket URLs with symbols, interval, and token', () => {
    const url = buildStreamUrl(
      { backendUrl: 'http://127.0.0.1:20001', token: 'desktop-token' },
      ['000001.SZ', '600000.SH'],
      3000,
    );

    expect(url).toBe('ws://127.0.0.1:20001/api/v1/ws/stream?symbols=000001.SZ%2C600000.SH&interval_ms=3000&token=desktop-token');
  });

	it('builds same-origin websocket origin from page location', () => {
		vi.stubGlobal('location', { origin: 'https://127.0.0.1:8443' });
		expect(resolveBackendOrigin({ backendUrl: '', token: '' })).toBe('https://127.0.0.1:8443');
		expect(resolveBackendOrigin({ backendUrl: 'http://127.0.0.1:20001/', token: '' })).toBe('http://127.0.0.1:20001');
		expect(buildStreamUrl({ backendUrl: '', token: 't' }, ['000001.SZ'], 3000))
			.toBe('wss://127.0.0.1:8443/api/v1/ws/stream?symbols=000001.SZ&interval_ms=3000&token=t');
	});

	it('uses a relative fetch URL when backendUrl is empty', async () => {
		const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{"ok":true}', {
			status: 200,
			headers: { 'Content-Type': 'application/json' },
		}));
		await requestJSON({ backendUrl: '', token: '' }, '/api/v1/sources?mode=test');
		expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/sources?mode=test');
	});

	it('adds a correlation ID to HTTP requests', async () => {
		const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{"ok":true}', {
			status: 200,
			headers: { 'Content-Type': 'application/json', 'X-Request-ID': 'backend-id' },
		}));

		await requestJSON({ backendUrl: 'http://127.0.0.1:20001', token: 'desktop-token' }, '/api/v1/sources?mode=test');

		const requestInit = fetchMock.mock.calls[0][1];
		const headers = requestInit?.headers as Headers;
		expect(headers.get('Authorization')).toBe('Bearer desktop-token');
		expect(headers.get('X-Request-ID')).toMatch(/\S+/);
	});
});
