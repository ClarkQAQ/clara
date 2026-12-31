import { fileURLToPath } from 'node:url'
import config from './tsconfig.modules.json' with { type: 'json' }

const paths: Record<string, string[]> = config.compilerOptions.paths

export function moduleFile(id: string, path: string) {
  return paths[`@clara/${id}/*`][0].replace('*', path)
}

export const moduleAliases = Object.fromEntries(
  Object.entries(paths).map(([key, [path]]) => [
    key.slice(0, -2), fileURLToPath(new URL(path.slice(0, -2), import.meta.url)),
  ]),
)
