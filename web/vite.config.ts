import { fileURLToPath } from 'node:url'
import { defineConfig, type Connect } from 'vite'
import react from '@vitejs/plugin-react'
import { isAppPage, settingsPages } from './src/app/routing/app-routes.ts'
import { moduleAliases } from './module-paths.ts'
import { productBrand } from './product-brand.ts'
import { buildChunks } from './build-chunks.ts'
import { officePreviewAssets } from './file-format-office-assets.ts'
import { pdfPreviewAssets } from './file-format-pdf-assets.ts'

const serveAppPage: Connect.NextHandleFunction = (request, response, next) => {
  if (request.method === 'GET' || request.method === 'HEAD') {
    const target = request.url ?? '/'
    const queryStart = target.indexOf('?')
    const pathname = queryStart === -1 ? target : target.slice(0, queryStart)
    const query = queryStart === -1 ? '' : target.slice(queryStart)
    if (pathname === '/.well-known/change-password') {
      response.writeHead(307, {Location: settingsPages.securityPassword})
      response.end()
      return
    }
    if (pathname === '/debug/clara-face' || pathname === '/debug/clara-face/') request.url = '/face-preview.html' + query
    else if (isAppPage(pathname, query)) request.url = '/index.html' + query
    else if (query && isAppPage(pathname)) {
      response.statusCode = 404
      response.end()
      return
    }
  }
  next()
}

const backend = process.env.CLARA_DEV_BACKEND || 'http://127.0.0.1:8080'
export default defineConfig({
  appType: 'mpa',
  css: {
    postcss: {
      plugins: [{
        postcssPlugin: 'clara-office-focus',
        Rule(rule) {
          if (!rule.selector.includes(':focus')) return
          const file = rule.source?.input.file?.replaceAll('\\', '/') ?? ''
          if (!/\/node_modules\/(?:@(?:docx|pptx)-editor\.dev|react-data-grid)\//.test(file)) return
          rule.walkDecls(/^(?:outline(?:-offset|-color)?|border-color|box-shadow)$/, declaration => {
            if (declaration.value !== 'none') declaration.remove()
          })
        },
      }],
    },
  },
  resolve: {
    // Video.js only imports c, which ships with React 19.
    alias: {...moduleAliases, 'react-compiler-runtime': 'react/compiler-runtime'},
  },
  build: {
    assetsDir: 'assets/versioned',
    manifest: true,
    rolldownOptions: {
      input: ['index.html', 'face-preview.html'].map(page => fileURLToPath(new URL(page, import.meta.url))),
    },
  },
  plugins: [
    productBrand(),
    react(),
    buildChunks(),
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
    fs: {allow: ['.', '../modules', '../custom'].map(path => fileURLToPath(new URL(path, import.meta.url)))},
    proxy: {
      '^/api(?:[/?]|$)': {target: backend, ws: true},
    },
  },
})
