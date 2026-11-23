import { readFile, readdir } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import type { Plugin } from 'vite'

const require = createRequire(import.meta.url)
const manifest: string = require.resolve('pdfjs-dist/package.json')
const {version} = require(manifest) as {version: string}
const prefix = `assets/pdfjs/${version}/`

async function pdfAssets() {
  const source = dirname(manifest)
  const entries = await Promise.all(['cmaps', 'standard_fonts'].map(async directory => (
    (await readdir(join(source, directory), {withFileTypes: true})).flatMap(file => file.isFile() ? [[
      prefix + directory + '/' + file.name, join(source, directory, file.name),
    ] as const] : [])
  )))
  return new Map(entries.flat())
}

export function pdfPreviewAssets(): Plugin {
  return {
    name: 'clara-pdf-preview-assets',
    async configureServer(server) {
      const files = await pdfAssets()
      server.middlewares.use((request, response, next) => {
        const pathname = (request.url ?? '').split('?')[0]
        const file = files.get(pathname.slice(1))
        if (!file || (request.method !== 'GET' && request.method !== 'HEAD')) {
          next()
          return
        }
        void readFile(file).then(data => {
          response.setHeader('Content-Type', 'application/octet-stream')
          response.setHeader('Content-Length', data.length)
          response.end(request.method === 'GET' ? data : undefined)
        }, next)
      })
    },
    async generateBundle() {
      const files = await pdfAssets()
      await Promise.all(Array.from(files, async ([fileName, path]) => {
        this.emitFile({type: 'asset', fileName, source: await readFile(path)})
      }))
    },
  }
}
