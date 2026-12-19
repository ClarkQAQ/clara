import {createHash} from 'node:crypto'
import type {Manifest} from 'vite'

const buildMeta = /    <meta name="clara-build" content="[a-f0-9]+" \/>\n/
const index = (await Bun.file('dist/index.html').text()).replace(buildMeta, '')
const files = [...new Bun.Glob('assets/**/*').scanSync({cwd: 'dist', onlyFiles: true})].sort()
const hash = createHash('sha256')
hash.update(createHash('sha256').update(index).digest())
for (const path of [...files.map(path => `dist/${path}`), 'dist/manifest.webmanifest', 'dist/wiki-codec.js',
  'dist/.vite/manifest.json', 'build-pwa.ts', 'src/app/pwa/pwa-worker.ts', 'src/app/pwa/pwa-cache.ts', 'src/app/routing/app-routes.ts', 'src/features/library/library-id.ts', 'app-routes.json']) {
  const digest = createHash('sha256').update(await Bun.file(path).bytes()).digest()
  hash.update(path).update('\0').update(digest)
}
const version = hash.digest('hex').slice(0, 16)
const assets = new Set(Array.from(index.matchAll(/<(?:script|link)\b[^>]*\s(?:src|href)="(\/assets\/[^"?#]+)"[^>]*>/g), match => match[1]))
const manifest: {icons: Array<{src: string}>} = await Bun.file('dist/manifest.webmanifest').json()
manifest.icons.forEach(({src}) => assets.add(src))
const chunks: Manifest = await Bun.file('dist/.vite/manifest.json').json()
const onDemand = new Set([
  'src/features/documents/formats/file-format-content.tsx',
  'src/features/documents/editor/markdown-editor.tsx',
  'src/features/documents/editor/markdown-equation.ts',
  'src/features/documents/editor/markdown-diagram.ts',
  'src/features/documents/editor/markdown-highlight.ts',
  'src/features/documents/media/file-video-player.tsx',
  'node_modules/heic-to/dist/csp/heic-to.js',
])
const visited = new Set<string>()

function precacheChunk(key: string) {
  if (visited.has(key)) return
  visited.add(key)
  const {file, css = [], assets: imports = [], imports: dependencies = [], dynamicImports = []} = chunks[key]
  for (const path of [file, ...css, ...imports]) assets.add(`/${path}`)
  dependencies.forEach(precacheChunk)
  for (const dependency of dynamicImports) {
    if (!onDemand.has(dependency)) precacheChunk(dependency)
  }
}

precacheChunk('index.html')

const build = await Bun.build({
  entrypoints: ['src/app/pwa/pwa-worker.ts'],
  target: 'browser',
  format: 'iife',
  minify: true,
  define: {CLARA_BUILD: JSON.stringify(version), CLARA_PRECACHE_ASSETS: JSON.stringify([...assets])},
})
await Bun.write('dist/service-worker.js', build.outputs[0])
await Bun.write('dist/index.html', index.replace('</head>', `  <meta name="clara-build" content="${version}" />\n  </head>`))
