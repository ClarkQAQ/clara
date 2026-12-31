import type { KnowledgePagePresence } from '../../../../web/src/rpc/cloud/v1/pages_pb'

export type TextCursor = {field:string; anchor:number; head:number; draft?:string}
export function textCursor(field:string, input:HTMLTextAreaElement | HTMLInputElement): TextCursor {
  const start = input.selectionStart ?? 0
  const end = input.selectionEnd ?? 0
  const backwards = input.selectionDirection === 'backward'
  return {field, anchor:backwards ? end : start, head:backwards ? start : end,
    draft:field === 'markdown' ? undefined : input.value}
}

export function cursorColor(person:KnowledgePagePresence) {
  if (person.agent) return '#7952b7'
  const [account] = person.clientId.split(':',1)
  const hue = Array.from(account).reduce((hash,ch) => (hash * 31 + ch.charCodeAt(0)) % 360,0)
  return 'hsl(' + hue + ' 58% 36%)'
}

export function selectionColor(person:KnowledgePagePresence) {
  return 'color-mix(in srgb,' + cursorColor(person) + ' 26%,transparent)'
}

export function sourcePosition(text:string, offset:number, raw:boolean) {
  if (!text.includes('\r\n')) return offset
  let position = offset
  for (const match of text.matchAll(/\r\n/g)) {
    if (match.index >= (raw ? position : offset)) break
    position += raw ? 1 : -1
  }
  return position
}
