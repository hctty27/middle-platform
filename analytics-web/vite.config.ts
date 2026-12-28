import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  base: './',
  plugins: [vue()],
  server: {
    port: 5175,
    proxy: {
      '/api/analytics': {
        target: 'http://127.0.0.1:8251',
        // SSO 写请求由后端核对浏览器 Origin 和原始 Host。
        changeOrigin: false
      }
    }
  }
})
