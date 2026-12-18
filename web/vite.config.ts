import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

const devOrigin = 'http://127.0.0.1:5173'
const coreOrigin = 'http://127.0.0.1:8081'

export default defineConfig({
  plugins: [react()],
  build: {
    outDir: '../internal/management/dist',
    emptyOutDir: true,
  },
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    proxy: {
      '/api': {
        target: coreOrigin,
        changeOrigin: true,
        configure: (proxy) => {
          proxy.on('proxyReq', (request, source) => {
            if (source.headers.origin === devOrigin) {
              request.setHeader('Origin', coreOrigin)
            }
          })
        },
      },
    },
  },
})
