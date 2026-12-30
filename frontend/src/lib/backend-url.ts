import type { BackendConfig } from './backend';

// resolveBackendOrigin 为 WebSocket / EventSource 提供绝对 base：
// 显式配置了后端地址时用配置值，否则使用当前页面 origin（同源反代场景）。
export function resolveBackendOrigin(config: BackendConfig): string {
	const configured = (config.backendUrl || '').trim().replace(/\/+$/, '');
	if (configured) return configured;
	const location = (globalThis as { location?: { origin?: string } }).location;
	if (location?.origin && location.origin !== 'null') return location.origin;
	return 'http://localhost';
}
