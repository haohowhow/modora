import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:8765',
        changeOrigin: false,
      },
      '/sub': {
        target: 'http://127.0.0.1:8765',
        changeOrigin: false,
      },
      '/healthz': {
        target: 'http://127.0.0.1:8765',
        changeOrigin: false,
      },
      '/readyz': {
        target: 'http://127.0.0.1:8765',
        changeOrigin: false,
      },
    },
  },
})
