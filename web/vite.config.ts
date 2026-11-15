import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

const backend = process.env.CLARA_DEV_BACKEND || 'http://127.0.0.1:8080'
export default defineConfig({
  plugins: [react()],
  server: {
    fs: {allow: [fileURLToPath(new URL('.', import.meta.url)), fileURLToPath(new URL('../internal/emoji', import.meta.url))]},
    proxy: {'/rpc': backend, '/files': backend, '/library': backend, '/v1': backend, '/automations': backend},
  },
})
