/// <reference types="vitest/config" />
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// 网关的默认监听地址（specs/001-token-gateway/contracts/dashboard-api.md）。
const gateway = 'http://127.0.0.1:8787';

// 代理不改写 Host：网关会校验 Origin 必须与 Host 同源（契约第 2 节），
// 改写成目标地址反而会让浏览器里的 POST 变成「跨源」而被拒绝。
const proxyRule = { target: gateway, changeOrigin: false };

export default defineConfig({
  plugins: [react()],
  // public/.keep 会随构建复制到 dist/.keep，这是 go:embed 在全新克隆上也能编译的占位文件。
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    chunkSizeWarningLimit: 1500,
    rollupOptions: {
      output: {
        manualChunks: {
          react: ['react', 'react-dom', 'react-router-dom'],
          antd: ['antd', '@ant-design/icons'],
          charts: ['recharts'],
        },
      },
    },
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      // 顺序很重要：/api/stream 要排在 /api 前面。SSE 是长连接，代理不能缓冲响应，
      // 也不能给连接加超时，否则事件流会被截断；网关自己每 15 秒发一次 ping 保活。
      '/api/stream': { ...proxyRule, selfHandleResponse: false, timeout: 0, proxyTimeout: 0 },
      '/api': proxyRule,
      '/v1': proxyRule,
    },
  },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
    clearMocks: true,
    restoreMocks: true,
    // 在 jsdom 里渲染 antd 的页面比较慢，单个用例的上限放宽一些。
    testTimeout: 60_000,
  },
});
