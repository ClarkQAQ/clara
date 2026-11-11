import { useRef, type FormEvent, type KeyboardEvent } from 'react'

type Replacement = { before: string; after: string; start: number; end: number }
const substitutions: [string, string][] = [
  ['<->', '↔'],
  ['...', '…'],
  ['--', '—'],
  ['->', '→'],
  ['<-', '←'],
  ['<=', '≤'],
  ['>=', '≥'],
  ['!=', '≠'],
]
export function punctuate(value: string, caret: number): { value: string; caret: number } | undefined {
  const prefix = value.slice(0, caret)
  const lines = prefix.split('\n')
  let fence: { character: string; length: number } | undefined
  for (const line of lines.slice(0, -1)) {
    const match = /^ {0,3}(`{3,}|~{3,})/.exec(line)
    if (!match) continue
    if (!fence) fence = { character: match[1][0], length: match[1].length }
    else if (fence.character === match[1][0] && match[1].length >= fence.length) fence = undefined
  }
  const line = lines.at(-1) ?? ''
  if (fence || /^\s*(?:`{3,}|~{3,}|\$ |>{1,2} | {4}|\t)/.test(line)) return
  let inline = 0
  for (const match of line.matchAll(/(?<!\\)(`+)/g)) {
    if (!inline) inline = match[1].length
    else if (inline === match[1].length) inline = 0
  }
  if (inline) return
  const word = line.match(/\S+$/)?.[0] ?? ''
  if (
    /(?:https?:|www\.|\w:\/\/|\]\(|[\w.-]+@)/i.test(word) ||
    /^\s*(?:const |let |var |func |import |export |return |if\s*\(|\/\/)/.test(line)
  )
    return
  // Complete a bidirectional arrow after the first two characters were replaced.
  const pairs: [string, string][] = [['←>', '↔'], ...substitutions]
  for (const [from, to] of pairs) {
    if (!prefix.endsWith(from)) continue
    const start = caret - from.length
    return { value: value.slice(0, start) + to + value.slice(caret), caret: start + to.length }
  }
  const quote = prefix.at(-1)
  if (quote === '"' || quote === "'") {
    const before = prefix.slice(0, -1)
    const openQuote = quote === '\"' ? '“' : '‘'
    const closeQuote = quote === '\"' ? '”' : '’'
    const unmatched = before.lastIndexOf(openQuote) > before.lastIndexOf(closeQuote)
    const apostrophe = quote === "'" && /[a-z\d]$/i.test(before)
    const opening = !unmatched && !apostrophe
    const replacement = quote === '"' ? (opening ? '“' : '”') : opening ? '‘' : '’'
    return { value: before + replacement + value.slice(caret), caret }
  }
}

export function useSmartPunctuation(enabled: boolean, change: (value: string) => void) {
  const last = useRef<Replacement>(undefined)
  const composed = useRef(false)
  function onInput(event: FormEvent<HTMLTextAreaElement>) {
    const node = event.currentTarget
    const input = event.nativeEvent as InputEvent
    last.current = undefined
    if (
      !enabled ||
      composed.current ||
      input.isComposing ||
      input.inputType !== 'insertText' ||
      !input.data ||
      input.data.length !== 1 ||
      node.selectionStart !== node.selectionEnd
    )
      return
    const result = punctuate(node.value, node.selectionStart)
    if (!result) return
    last.current = {
      before: node.value,
      after: result.value,
      start: node.selectionStart,
      end: node.selectionEnd,
    }
    node.value = result.value
    node.setSelectionRange(result.caret, result.caret)
    change(result.value)
  }
  function onKeyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    const previous = last.current
    if (!previous || event.currentTarget.value !== previous.after) return
    if (
      event.key === 'Backspace' ||
      ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'z' && !event.shiftKey)
    ) {
      event.preventDefault()
      change(previous.before)
      event.currentTarget.value = previous.before
      event.currentTarget.setSelectionRange(previous.start, previous.end)
      last.current = undefined
      return true
    }
    if (!['Shift', 'Control', 'Meta', 'Alt'].includes(event.key)) last.current = undefined
  }
  return {
    onInput,
    onKeyDown,
    onCompositionStart: () => {
      composed.current = true
      last.current = undefined
    },
    onCompositionEnd: () => {
      composed.current = false
    },
  }
}
