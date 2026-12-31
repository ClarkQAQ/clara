import { moduleFile } from './module-paths.ts'

const build = await Bun.build({
  entrypoints: [moduleFile('documents', 'web/editor/wiki-codec.ts')],
  target: 'browser',
  format: 'iife',
  minify: true,
})
await Bun.write('dist/wiki-codec.js', build.outputs[0])
