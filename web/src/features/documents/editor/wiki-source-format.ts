export type SourceRange = {value: string; from: number; to: number}
export type SourceEdit = {from: number; to: number; text: string; selectFrom?: number; selectTo?: number}
export type SourceFormatCommand = 'bold' | 'italic' | 'heading' | 'heading1' | 'heading3' | 'paragraph' | 'bullet' | 'ordered' | 'task' | 'quote' | 'code' | 'divider'

type LineCommand = Exclude<SourceFormatCommand, 'bold' | 'italic' | 'code' | 'divider'>

function lineStart(value: string, position: number) {
  return position === 0 ? 0 : value.lastIndexOf('\n', position - 1) + 1
}

function lineEnd(value: string, position: number) {
  const newline = value.indexOf('\n', position)
  return newline === -1 ? value.length : newline
}

function touchedLines({value, from, to}: SourceRange) {
  const end = to > from && value[to - 1] === '\n' ? to - 1 : to
  return {from:lineStart(value,from), to:lineEnd(value,end)}
}

export function insertWikiSourceBlock(range: SourceRange, markdown: string): SourceEdit {
  const {value} = range
  const {to:position} = touchedLines(range)
  const before = value.slice(0,position)
  const after = value.slice(position)
  const prefix = !before || before.endsWith('\n\n') ? '' : before.endsWith('\n') ? '\n' : '\n\n'
  const suffix = after.startsWith('\n\n') ? '' : after.startsWith('\n') ? '\n' : '\n\n'
  const text = prefix + markdown + suffix
  const cursor = position + text.length + (suffix ? 0 : 1)
  return {from:position, to:position, text, selectFrom:cursor, selectTo:cursor}
}

function markerRun(value: string, start: number, marker: string, direction: 1 | -1, limit: number) {
  let length = 0
  for (let position = start; length < limit && value[position] === marker; position += direction) length++
  return length
}

function removeInlineMarker(value: string, from: number, to: number, size: number, adjacent: boolean): SourceEdit | undefined {
  for (const marker of ['*','_']) {
    const length = to - from
    if (!adjacent && length < 2 * size) continue
    const left = markerRun(value, adjacent ? from - 1 : from, marker, adjacent ? -1 : 1, adjacent ? from : length - size)
    const right = markerRun(value, adjacent ? to : to - 1, marker, adjacent ? 1 : -1, adjacent ? value.length - to : length - left)
    const marked = size === 1 ? left % 2 === 1 && right % 2 === 1 : left >= 2 && right >= 2
    if (!marked) continue
    const opening = adjacent ? from - left : from
    let escapes = 0
    for (let position = opening - 1; value[position] === '\\'; position--) escapes++
    if (escapes % 2) continue
    const start = adjacent ? from - size : from
    const text = adjacent ? value.slice(from,to) : value.slice(from + size,to - size)
    return {from:start, to:adjacent ? to + size : to, text, selectFrom:start, selectTo:start + text.length}
  }
}

function inlineSpan(value: string, from: number, to: number, size: number): SourceEdit {
  const unwrapped = removeInlineMarker(value,from,to,size,true) ?? removeInlineMarker(value,from,to,size,false)
  if (unwrapped) return unwrapped
  const mark = '*'.repeat(size)
  return {from, to, text:mark + value.slice(from,to) + mark, selectFrom:from + size, selectTo:to + size}
}

function inlineFormat({value, from, to}: SourceRange, size: number): SourceEdit {
  if (from === to) return inlineSpan(value,from,to,size)
  const edits: SourceEdit[] = []
  let start = from
  for (const line of value.slice(from,to).split('\n')) {
    const parsed = start === lineStart(value,start) ? parseLine(line) : undefined
    const body = parsed?.body ?? line
    const first = body.search(/\S/u)
    if (first !== -1) {
      const begin = start + line.length - body.length
      const content = parsed?.heading ? withoutClosingHashes(body) : body
      const end = begin + content.trimEnd().length
      if (begin + first < end) edits.push(inlineSpan(value,begin + first,end,size))
    }
    start += line.length + 1
  }
  if (!edits.length) return inlineSpan(value,to,to,size)
  const first = edits[0]
  const last = edits[edits.length - 1]
  let end = first.from
  let text = ''
  let selectTo = first.from
  for (const edit of edits) {
    text += value.slice(end,edit.from)
    selectTo = first.from + text.length + (edit.selectTo! - edit.from)
    text += edit.text
    end = edit.to
  }
  return {from:first.from, to:last.to, text, selectFrom:first.selectFrom, selectTo}
}

function parseLine(line: string) {
  const context = /^[ \t]*(?:>[ \t]*)*/.exec(line)![0]
  const rest = line.slice(context.length)
  const heading = /^(#{1,6})(?:[ \t]+|$)/.exec(rest)
  if (heading) return {context, body:rest.slice(heading[0].length), heading:heading[1], marker:'', checked:undefined}
  const list = /^([-+*]|\d{1,9}[.)])(?:[ \t]+|$)/.exec(rest)
  if (!list) return {context, body:rest, heading:'', marker:'', checked:undefined}
  const item = rest.slice(list[0].length)
  const task = /^\[([ xX])\](?:[ \t]+|$)/.exec(item)
  return {context, body:task ? item.slice(task[0].length) : item, heading:'', marker:list[1], checked:task?.[1]}
}

function withoutClosingHashes(body: string) {
  return body.replace(/(?:^|[ \t]+)#+[ \t]*$/,'')
}

function mapLineOffset(before: string, after: string, offset: number) {
  if (before === after) return offset
  let prefix = 0
  let suffix = 0
  while (prefix < before.length && prefix < after.length && before[prefix] === after[prefix]) prefix++
  const content = after.slice(prefix)
  const preserved = content ? before.indexOf(content,prefix) : -1
  if (preserved > prefix) return offset < prefix ? offset : prefix + Math.max(0,Math.min(content.length,offset - preserved))
  while (suffix < before.length - prefix && suffix < after.length - prefix &&
    before[before.length - 1 - suffix] === after[after.length - 1 - suffix]) suffix++
  if (offset >= before.length - suffix) return after.length - (before.length - offset)
  return Math.min(offset,after.length - suffix)
}

function lineFormat(range: SourceRange, command: LineCommand): SourceEdit {
  const {value} = range
  const {from, to} = touchedLines(range)
  const lines = value.slice(from,to).split('\n')
  const parsed = lines.map(parseLine)
  const nonblank = parsed.filter((_,index) => !!lines[index].trim())
  const quoted = /^([ \t]*)>[ \t]?/
  const headingMarker = command === 'heading1' ? '#' : command === 'heading3' ? '###' : '##'
  const remove = nonblank.length > 0 && nonblank.every(({context,heading,marker,checked}) => {
    if (command === 'quote') return quoted.test(context)
    if (command.startsWith('heading')) return heading === headingMarker
    if (command === 'bullet') return /^[-+*]$/.test(marker) && checked === undefined
    if (command === 'ordered') return /^\d/.test(marker) && checked === undefined
    return false
  })
  let ordinal = 0
  const next = lines.map((line,index) => {
    if (!line.trim() && lines.length > 1) {
      ordinal = 0
      return line
    }
    if (command === 'quote') {
      if (remove) return line.replace(quoted,'$1')
      return quoted.test(line) ? line : line.replace(/^[ \t]*/, '$&> ')
    }
    const {context, body, heading, marker, checked} = parsed[index]
    const plain = heading ? withoutClosingHashes(body) : body
    if (remove || command === 'paragraph') return context + plain
    if (command.startsWith('heading')) return context + headingMarker + ' ' + body
    if (command === 'bullet') return context + '- ' + plain
    if (command === 'ordered') return context + (++ordinal) + '. ' + plain
    return context + (marker || '-') + ' [' + (checked === ' ' ? 'x' : ' ') + '] ' + plain
  })
  const text = next.join('\n')
  function map(position: number) {
    let before = from
    let after = from
    for (let index = 0; index < lines.length; index++) {
      const line = lines[index]
      if (position <= before + line.length) return after + mapLineOffset(line,next[index],position - before)
      before += line.length + 1
      after += next[index].length + 1
    }
    return position + text.length - (to - from)
  }
  return {from, to, text, selectFrom:map(range.from), selectTo:map(range.to)}
}

function enclosingFence(value: string, from: number, to: number) {
  let opening: {from: number; content: number; marker: string} | undefined
  for (let start = 0; start < value.length && (start <= to || opening);) {
    const end = lineEnd(value,start)
    const match = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(value.slice(start,end))
    if (match) {
      const [, marker, info] = match
      if (opening) {
        if (marker[0] === opening.marker[0] && marker.length >= opening.marker.length && !info.trim()) {
          if (from >= opening.from && to <= end) return {...opening, end, close:start}
          opening = undefined
        }
      } else if (marker[0] !== '`' || !info.includes('`')) {
        opening = {from:start, content:end + 1, marker}
      }
    }
    start = end + 1
  }
}

function codeFormat(range: SourceRange): SourceEdit {
  const {value} = range
  const {from, to} = touchedLines(range)
  const fenced = enclosingFence(value,from,to)
  if (fenced) {
    const text = value.slice(fenced.content,fenced.close - 1)
    const map = (point: number) => fenced.from + Math.max(0,Math.min(text.length,point - fenced.content))
    return {from:fenced.from, to:fenced.end, text, selectFrom:map(range.from), selectTo:map(range.to)}
  }
  const body = value.slice(from,to)
  let width = 3
  for (const match of body.matchAll(/`+/g)) width = Math.max(width,match[0].length + 1)
  const delimiter = '`'.repeat(width)
  return {from, to, text:delimiter + '\n' + body + '\n' + delimiter,
    selectFrom:range.from + width + 1, selectTo:Math.min(range.to,to) + width + 1}
}

export function formatWikiSource(range: SourceRange, command: SourceFormatCommand): SourceEdit {
  switch (command) {
    case 'bold': return inlineFormat(range,2)
    case 'italic': return inlineFormat(range,1)
    case 'code': return codeFormat(range)
    case 'divider': return insertWikiSourceBlock(range,'---')
    default: return lineFormat(range,command)
  }
}
