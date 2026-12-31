import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import type { Plugin } from 'vite'
import { brand } from './src/app/brand/modules.gen.ts'

type Brand = {name: string; shortName?: string; icons?: URL}

export function productBrand(product: Brand = brand ?? {name: 'Clara'}): Plugin {
  const assets = new Map<string, Buffer>()
  const manifest = JSON.parse(readFileSync(new URL('./public/manifest.webmanifest', import.meta.url), 'utf8'))
  manifest.name = product.name
  manifest.short_name = product.shortName ?? product.name
  assets.set('/manifest.webmanifest', Buffer.from(JSON.stringify(manifest)))
  if (product.icons) {
    for (const file of ['favicon-16.png', 'favicon-32.png', 'apple-touch-icon.png', 'brand-mark.png',
      'app-icon-192.png', 'app-icon-512.png', 'app-icon-maskable-512.png']) {
      assets.set('/assets/clara/' + file, readFileSync(new URL(file, product.icons)))
    }
  }
  return {
    name: 'clara-brand',
    config: () => ({define: {__CLARA_BRAND_NAME__: JSON.stringify(product.name)}}),
    transformIndexHtml(html) {
      const name = product.name.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
      return html.replace('<title>Clara</title>', () => '<title>' + name + '</title>')
    },
    configureServer(server) {
      server.middlewares.use((request, response, next) => {
        const path = request.url?.split('?')[0] ?? ''
        const data = assets.get(path)
        if (!data) return next()
        response.setHeader('Content-Type', path.endsWith('.png') ? 'image/png' : 'application/manifest+json')
        response.end(data)
      })
    },
    writeBundle({dir}) {
      for (const [path, data] of assets) writeFileSync(join(dir ?? 'dist', path), data)
    },
  }
}
