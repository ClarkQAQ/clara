import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { adminSection } from './src/admin-route.ts'

const backend = process.env.CLARA_DEV_BACKEND || 'http://127.0.0.1:8080'
export default defineConfig({
  appType: 'mpa',
  plugins: [
    react(),
    {
      name: 'clara-admin-pages',
      configureServer(server) {
        server.middlewares.use((request, _response, next) => {
          if (request.method === 'GET' || request.method === 'HEAD') {
            const {pathname, search} = new URL(request.url ?? '/', 'http://localhost')
            if (pathname === '/admin' || adminSection(pathname)) request.url = '/index.html' + search
          }
          next()
        })
      },
    },
  ],
  server: {
    fs: {allow: [fileURLToPath(new URL('.', import.meta.url)), fileURLToPath(new URL('../internal/emoji', import.meta.url))]},
    proxy: {
      '^/api(?:[/?]|$)': {target: backend, ws: true},
    },
  },
})
