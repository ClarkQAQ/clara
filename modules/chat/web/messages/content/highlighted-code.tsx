import { useEffect, useMemo, useState, type ReactNode } from 'react'

function highlightedCode(source: string, language: string, highlight: typeof import('@clara/documents/web/editor/markdown-highlight').highlight) {
  const parts: ReactNode[] = []
  let cursor = 0
  for (const {from, to, style} of highlight(language, source)) {
    if (cursor < from) parts.push(source.slice(cursor, from))
    parts.push(<span key={from} className={style}>{source.slice(from, to)}</span>)
    cursor = to
  }
  parts.push(source.slice(cursor))
  return parts
}

export function HighlightedCode({source, language}: {source: string; language: string}) {
  const [syntax, setSyntax] = useState<typeof import('@clara/documents/web/editor/markdown-highlight')>()
  useEffect(() => { void import('@clara/documents/web/editor/markdown-highlight').then(setSyntax).catch(() => {}) }, [])
  const code = useMemo(() => syntax ? highlightedCode(source, language, syntax.highlight) : source, [syntax, source, language])
  return <code>{code}</code>
}
