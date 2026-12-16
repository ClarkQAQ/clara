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
export function punctuationEdit(prefix: string) {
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
    return {from: prefix.length - from.length, text: to}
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
    return {from: before.length, text: replacement}
  }
}

export function punctuate(value: string, caret: number) {
  const edit = punctuationEdit(value.slice(0, caret))
  if (!edit) return
  return {value: value.slice(0, edit.from) + edit.text + value.slice(caret), caret: edit.from + edit.text.length}
}
