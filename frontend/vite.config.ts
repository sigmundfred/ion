import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// In development, /api is proxied to the core so no CORS setup is needed:
//   ION_CORE=http://192.168.1.20:8080 npm run dev
const core = process.env.ION_CORE ?? 'http://localhost:8080'

export default defineConfig({
  plugins: [react()],
  base: './',
  server: {
    proxy: {
      '/api': { target: core, changeOrigin: true },
    },
  },
  preview: {
    proxy: {
      '/api': { target: core, changeOrigin: true },
    },
  },
})
