import { parse } from 'node:path'
import { normalizePath, type Plugin, type Rolldown } from 'vite'

const chunkKB = 500
const chunkBytes = chunkKB * 1000

// Rolldown can split between modules, but each of these libraries ships prebuilt modules.
const lazyModuleKB = new Map([
  ['@docx-editor.dev/core', 1250],
  ['@docx-editor.dev/i18n', 900],
  ['@docx-editor.dev/react', 550],
  ['@pptx-editor.dev/core', 800],
  ['@mermaid-js/parser', 650],
  ['elkjs', 1500],
  ['emf-converter', 1350],
  ['exceljs', 950],
  ['heic-to', 3250],
])
const largestKB = Math.max(...lazyModuleKB.values())

const codeSplitting: Rolldown.CodeSplittingOptions = {
  groups: [
    {name: 'markdown-parsers', test: /node_modules[\\/](?:markdown-it|yaml)[\\/]/, entriesAware: true},
    {name: 'exceljs', test: /node_modules[\\/]exceljs[\\/]/},
    {name: 'elkjs', test: /node_modules[\\/]elkjs[\\/]/},
    {name: 'docx-controls', test: /node_modules[\\/](?:@radix-ui|class-variance-authority)[\\/]/, entriesAware: true},
    {
      // Preserve the editors' separate entry graphs when splitting their larger modules.
      debugName: 'office',
      name: id => 'office-' + parse(id).name,
      test: /node_modules[\\/]@(?:docx|pptx)-editor\.dev[\\/]/,
      entriesAware: true,
      minModuleSize: chunkBytes,
      maxSize: chunkBytes,
    },
  ],
}

function initialChunks(bundle: Rolldown.OutputBundle) {
  const initial = new Set<string>()
  for (const file of Object.values(bundle)) {
    if (file.type === 'chunk' && file.isEntry) initial.add(file.fileName)
  }
  for (const path of initial) {
    const file = bundle[path]
    if (file?.type === 'chunk') file.imports.forEach(dependency => initial.add(dependency))
  }
  return initial
}

export function buildChunks(): Plugin {
  return {
    name: 'clara-build-chunks',
    apply: 'build',
    config() {
      return {build: {chunkSizeWarningLimit: largestKB, rolldownOptions: {output: {codeSplitting}}}}
    },
    generateBundle: {
      // Measure the final code after Vite inserts the module preload lists.
      order: 'post',
      handler(_, bundle) {
        if (!this.environment.config.build.minify) return
        const initial = initialChunks(bundle)
        for (const file of Object.values(bundle)) {
          if (file.type !== 'chunk') continue
          const size = Buffer.byteLength(file.code) / 1000
          // Vite reports anything above the largest budget.
          if (size <= chunkKB || size > largestKB) continue
          let limit = chunkKB
          if (!initial.has(file.fileName) && file.moduleIds.length === 1) {
            const name = normalizePath(file.moduleIds[0]).match(/^.*\/node_modules\/((?:@[^/]+\/)?[^/]+)\//)?.[1]
            if (name) limit = lazyModuleKB.get(name) ?? chunkKB
          }
          if (size > limit) this.warn(`${file.fileName} is ${size.toFixed(2)} kB after minification (limit ${limit} kB).`)
        }
      },
    },
  }
}
