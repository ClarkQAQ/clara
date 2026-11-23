import { readFile, readdir } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { Plugin } from 'vite'

const require = createRequire(import.meta.url)
const officePackages = [
  '@docx-editor.dev/core', '@docx-editor.dev/react', '@docx-editor.dev/fonts', '@docx-editor.dev/fonts-cjk', '@docx-editor.dev/i18n',
  '@pptx-editor.dev/core', '@pptx-editor.dev/react', '@pptx-editor.dev/i18n', 'exceljs', 'react-data-grid',
]

async function notices(directory: string) {
  const files = await readdir(directory, {withFileTypes: true})
  const topLevel = files.filter(file => file.isFile() && /^(?:license|third_party_notices)(?:\.|$)/i.test(file.name))
    .map(file => file.name)
  if (!files.some(file => file.name === 'licenses' && file.isDirectory())) return topLevel
  const bundled = await readdir(join(directory, 'licenses'), {withFileTypes: true})
  return [...topLevel, ...bundled.filter(file => file.isFile()).map(file => 'licenses/' + file.name)]
}

export function officePreviewAssets(): Plugin {
  return {
    name: 'clara-office-preview-notices',
    async generateBundle() {
      await Promise.all(officePackages.map(async packageName => {
        const directory = packageName === 'exceljs' ? dirname(require.resolve('exceljs/package.json')) :
          dirname(dirname(fileURLToPath(import.meta.resolve(packageName))))
        const files = await notices(directory)
        await Promise.all(files.map(async name => {
          this.emitFile({type: 'asset', fileName: `assets/licenses/office/${packageName.replace(/^@/, '')}/${name}`,
            source: await readFile(join(directory, name))})
        }))
      }))
    },
  }
}
