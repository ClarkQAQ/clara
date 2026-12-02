import { fileURLToPath } from 'node:url'
import { defineConfig, type Connect } from 'vite'
import react from '@vitejs/plugin-react'
import { isAppPage } from './src/app-routes.ts'
import { officePreviewAssets } from './file-format-office-assets.ts'
import { pdfPreviewAssets } from './file-format-pdf-assets.ts'

const serveAppPage: Connect.NextHandleFunction = (request, _response, next) => {
  if (request.method === 'GET' || request.method === 'HEAD') {
    const target = request.url ?? '/'
    const queryStart = target.indexOf('?')
    const pathname = queryStart === -1 ? target : target.slice(0, queryStart)
    if (isAppPage(pathname)) request.url = '/index.html' + (queryStart === -1 ? '' : target.slice(queryStart))
  }
  next()
}

const backend = process.env.CLARA_DEV_BACKEND || 'http://127.0.0.1:8080'
export default defineConfig({
  appType: 'mpa',
  build: {assetsDir: 'assets/versioned', manifest: true},
  plugins: [
    react(),
    officePreviewAssets(),
    pdfPreviewAssets(),
    {
      name: 'clara-app-pages',
      configureServer(server) {
        server.middlewares.use(serveAppPage)
      },
      configurePreviewServer(server) {
        server.middlewares.use(serveAppPage)
      },
    },
  ],
  server: {
    fs: {allow: [fileURLToPath(new URL('.', import.meta.url))]},
    proxy: {
      '^/api(?:[/?]|$)': {target: backend, ws: true},
    },
  },
})
