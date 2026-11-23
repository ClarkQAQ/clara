import manifest from '../app-routes.json'

export const appPages = manifest.pages
export const adminPages = manifest.admin

const pageRoutes = [...Object.values(appPages), ...Object.values(adminPages)]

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
  return params
}

export function isAppPage(pathname: string) {
  return pageRoutes.some(pattern => matchPageRoute(pathname, pattern) !== undefined)
}
