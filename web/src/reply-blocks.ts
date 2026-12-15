import { createContext } from 'react'

export type ReplyPhase = 'streaming' | 'partial' | 'live' | 'history'
export type DraftActions = {append: (text: string) => void}

export const ReplyControls = createContext<{
  draft: DraftActions | null
  expanded?: string
  expand: (id?: string) => void
} | undefined>(undefined)

// Markdown also accepts an implicit closing fence at EOF. Only an explicit
// matching delimiter marks a complete interactive block.
export function replyBlock(raw: string) {
  const opening = /^(`{3,}|~{3,})[ \t]*(clara-html|clara-ui|html)(?:[ \t]+([^\r\n]*))?\r?(?:\n|$)/i.exec(raw)
  if (!opening) return
  const [, fence, language, title] = opening
  const body = raw.slice(opening[0].length)
  const last = body.lastIndexOf('\n') + 1
  const closing = /^ {0,3}(`+|~+)[ \t]*\r?$/.exec(body.slice(last))?.[1]
  const closed = !!closing && closing.startsWith(fence)
  return {
    language: language.toLowerCase(),
    title: title?.trim(),
    source: closed ? body.slice(0, last) : body,
    closed,
  }
}
