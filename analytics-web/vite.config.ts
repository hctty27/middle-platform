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
        changeOrigin: true
      }
    }
  }
})
