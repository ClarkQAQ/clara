import manifest from '../../../app-routes.json' with { type: 'json' }
import { libraryFileID } from '../../features/library/library-id.ts'

export const appPages = manifest.pages
export const adminPages = manifest.admin
export const settingsPages = manifest.settings

const pageRoutes = [...Object.values(appPages), ...Object.values(adminPages), ...Object.values(settingsPages)]

export function canonicalPagePath(pathname: string) {
  return pathname.length > 1 && pathname.endsWith('/') ? pathname.slice(0, -1) : pathname
}

export function matchPageRoute(pathname: string, pattern: string) {
  const parts = canonicalPagePath(pathname).split('/')
  const expected = pattern.split('/')
  if (parts.length !== expected.length) return undefined

  const params: Partial<Record<string, string>> = {}
  for (const [index, segment] of expected.entries()) {
    const actual = parts[index]
    if (segment.startsWith(':')) {
      if (!actual || /[?#]/.test(actual)) return undefined
      params[segment.slice(1)] = actual
    } else if (actual !== segment) return undefined
  }
  if (pattern === appPages.sharedStorageEntry && !libraryFileID(params.entryId)) return undefined
  return params
}

export function isAppPage(pathname: string, search = '') {
  const query = new URLSearchParams(search)
  for (const field of ['file', 'folder']) {
    const id = query.get(field)
    if (id && !libraryFileID(id)) return false
  }
  return pageRoutes.some(pattern => matchPageRoute(pathname, pattern) !== undefined)
}
