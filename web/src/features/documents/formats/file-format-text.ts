import { DisplayError } from '../../../shared/errors/errors'

const utf8 = new TextEncoder()
const bom = '\uFEFF'
const maxTableCells = 500_000
const maxTableColumns = 1_024

type LineEnding = '\r\n' | '\n' | '\r'

export function readUTF8(data: ArrayBuffer) {
  const source = new TextDecoder('utf-8', {fatal: true, ignoreBOM: true}).decode(data)
  if (source.includes('\0')) throw new Error('File contains binary data')
  const hasBOM = source.startsWith(bom)
  return {text: hasBOM ? source.slice(1) : source, hasBOM}
}

function lineEnding(text: string): LineEnding {
  return /\r\n|\n|\r/.exec(text)?.[0] as LineEnding ?? '\n'
}

function encodeUTF8(text: string, hasBOM: boolean, mime: string) {
  return new Blob([utf8.encode(hasBOM ? bom + text : text)], {type: mime})
}

export function readTextFile(data: ArrayBuffer, markdown: boolean) {
  const {text, hasBOM} = readUTF8(data)
  const newline = lineEnding(text)
  return {
    text: text.replace(/\r\n?/g, '\n'),
    save: (draft: string) => encodeUTF8(draft.replaceAll('\n', newline), hasBOM, markdown ? 'text/markdown' : 'text/plain'),
  }
}

export type DelimitedFile = {rows: string[][]; columns: number; save: (changes: ReadonlyMap<string, string>) => Blob}

export function tableCellKey(row: number, column: number) {
  return `${row}:${column}`
}

export function sheetColumnLabel(column: number) {
  let label = ''
  for (let index = column + 1; index > 0; index = Math.floor((index - 1) / 26)) {
    label = String.fromCharCode(65 + (index - 1) % 26) + label
  }
  return label
}

export function readDelimitedFile(data: ArrayBuffer, delimiter: ',' | '\t'): DelimitedFile {
  const {text, hasBOM} = readUTF8(data)
  const rows: string[][] = []
  let row: string[] = []
  let value = ''
  let state: 'start' | 'plain' | 'quoted' | 'afterQuote' = 'start'
  let columns = 1
  let cells = 0
  let newline: LineEnding | undefined
  let endsWithNewline = false

  function finishCell() {
    cells++
    if (row.length >= maxTableColumns || cells > maxTableCells) throw new Error('Table exceeds preview limits')
    row.push(value)
    value = ''
    state = 'start'
  }

  function finishRow() {
    finishCell()
    columns = Math.max(columns, row.length)
    rows.push(row)
    row = []
  }

  for (let index = 0; index < text.length; index++) {
    const char = text[index]
    endsWithNewline = false
    if (state === 'quoted') {
      if (char === '"' && text[index + 1] === '"') {
        value += char
        index++
      } else if (char === '"') {
        state = 'afterQuote'
      } else {
        value += char
      }
    } else if (char === delimiter) {
      finishCell()
    } else if (char === '\r' || char === '\n') {
      const crlf = char === '\r' && text[index + 1] === '\n'
      newline ??= crlf ? '\r\n' : char
      if (crlf) index++
      finishRow()
      endsWithNewline = true
    } else if (char === '"' && state === 'start') {
      state = 'quoted'
    } else {
      if (state === 'afterQuote' || char === '"') throw new Error('Invalid quoting in table')
      value += char
      state = 'plain'
    }
  }
  if (state === 'quoted') throw new Error('Unterminated quoted table field')
  if (!endsWithNewline) finishRow()

  const mime = delimiter === ',' ? 'text/csv' : 'text/tab-separated-values'
  return {rows, columns, save(changes) {
    const changedRows = new Map<number, string[]>()
    for (const [key, value] of changes) {
      const [row, column] = key.split(':').map(Number)
      const values = changedRows.get(row) ?? rows[row]?.slice()
      if (!values || !Number.isInteger(column) || column < 0 || column >= columns) throw new DisplayError('无法保存此单元格')
      values[column] = value
      changedRows.set(row, values)
    }
    const end = newline ?? '\n'
    const output = rows.map((original, row) => (changedRows.get(row) ?? original).map(value => (
      value.includes(delimiter) || /["\r\n]/.test(value) ? '"' + value.replaceAll('"', '""') + '"' : value
    )).join(delimiter)).join(end)
    return encodeUTF8(output + (endsWithNewline ? end : ''), hasBOM, mime)
  }}
}
