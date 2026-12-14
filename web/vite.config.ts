import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
export default defineConfig({
  plugins: [vue(), tailwindcss()],
  base: '/assets/',
  build: { assetsDir: 'chunks' },
  server: { proxy: { '/api/v1': { target: 'http://127.0.0.1:8001', ws: true } } },
})
