import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { adminSection } from './src/admin-route.ts'
import { knowledgeRoute } from './src/knowledge-route.ts'
import { officePreviewAssets } from './file-format-office-assets.ts'
import { pdfPreviewAssets } from './file-format-pdf-assets.ts'

const backend = process.env.CLARA_DEV_BACKEND || 'http://127.0.0.1:8080'
export default defineConfig({
  appType: 'mpa',
  plugins: [
    react(),
    officePreviewAssets(),
    pdfPreviewAssets(),
    {
      name: 'clara-app-pages',
      configureServer(server) {
        server.middlewares.use((request, _response, next) => {
          if (request.method === 'GET' || request.method === 'HEAD') {
            const {pathname, search} = new URL(request.url ?? '/', 'http://localhost')
            if (pathname === '/admin' || adminSection(pathname) || knowledgeRoute(pathname)) request.url = '/index.html' + search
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
