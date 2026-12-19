export function localMarkdownPath(href: string, path = '/') {
  if (/^[a-z][a-z\d+.-]*:|^[#?]/i.test(href)) return
  const base = new URL(location.origin)
  base.pathname = path
  try {
    return decodeURIComponent(new URL(href, base).pathname)
  } catch {
    return
  }
}
