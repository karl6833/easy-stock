import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// 开发/预览阶段用 Vite 自带代理验证同源相对路径（/api 转发到本机 Go 后端），
// 最终生产部署由 Nginx/Caddy 做同样的同源反代。
const backendTarget = process.env.VITE_A_STOCK_BACKEND_PROXY_TARGET || 'http://127.0.0.1:20081';
const apiProxy = {
  '/api': {
    target: backendTarget,
    changeOrigin: false,
    ws: true,
  },
};

export default defineConfig({
  base: './',
  plugins: [react()],
  server: {
    host: '127.0.0.1',
    port: 20073,
    proxy: apiProxy,
  },
  preview: {
    host: '127.0.0.1',
    port: 20073,
    proxy: apiProxy,
  },
});
