import MarkdownIt from 'markdown-it'
import type { SourceEdit, SourceRange } from './wiki-source-format'

export type SourceTableCommand = 'add-row' | 'add-column' | 'delete-row' | 'delete-column' | 'delete-table'

type SourceLine = {text: string; from: number; to: number}
type Cell = {from: number; to: number; text: string}
type TableRow = SourceLine & {prefix: string; suffix: string; cells: Cell[]}

const markdown = new MarkdownIt({html: false})
const maxRows = 250
const maxColumns = 30
const blankCell = '   '

function splitTableRow(line: SourceLine): TableRow | undefined {
  const start = line.text.search(/\S/u)
  const end = line.text.trimEnd().length
  const pipes: number[] = []
  for (let index = start; index >= 0 && index < end; index++) {
    if (line.text[index] === '|' && line.text[index - 1] !== '\\') pipes.push(index)
  }
  if (pipes.length === 0) return

  const from = pipes[0] === start ? start + 1 : start
  const to = pipes.at(-1) === end - 1 ? end - 1 : end
  if (from > to) return

  const ends = [...pipes.filter(pipe => pipe >= from && pipe < to), to]
  const cells = ends.map((cellTo, index) => {
    const cellFrom = index === 0 ? from : ends[index - 1] + 1
    return {from: cellFrom, to: cellTo, text: line.text.slice(cellFrom, cellTo)}
  })
  return {...line, prefix: line.text.slice(0, from), suffix: line.text.slice(to), cells}
}

function cellAt(row: TableRow, offset: number): number {
  const index = row.cells.findIndex(cell => offset - row.from <= cell.to)
  return index === -1 ? row.cells.length - 1 : index
}

function renderRow(row: TableRow, cells: string[], removedFirst: boolean): string {
  const last = cells.length - 1
  let {prefix, suffix} = row
  if (!prefix.endsWith('|') && (removedFirst || last === 0 || !cells[0].trim())) prefix += '|'
  if (!suffix.startsWith('|') && (last === 0 || !cells[last].trim())) suffix = '|' + suffix
  const contents = cells.map((cell, index) =>
    cell.endsWith('\\') && (index < last || suffix.startsWith('|')) ? cell + ' ' : cell)
  return prefix + contents.join('|') + suffix
}

export function findWikiSourceTable({value, from, to}: SourceRange) {
  if (from < 0 || to < from || to > value.length) return
  let offset = 0
  const lines = value.split('\n').map(text => {
    const line = {text, from: offset, to: offset + text.length}
    offset = line.to + 1
    return line
  })
  const table = markdown.parse(value, {}).find(token => {
    if (token.type !== 'table_open' || token.level !== 0 || !token.map) return false
    const [start, end] = token.map
    return from >= lines[start].from && to <= lines[end - 1].to
  })
  if (!table?.map) return

  const rows: TableRow[] = []
  const [start, end] = table.map
  for (const line of lines.slice(start, end)) {
    const row = splitTableRow(line)
    // Markdown-it accepts ragged rows and can consume adjacent plain text as a row.
    if (!row || (rows.length > 0 && row.cells.length !== rows[0].cells.length)) return
    rows.push(row)
  }

  const width = rows[0].cells.length
  const tableFrom = rows[0].from
  const tableTo = rows.at(-1)!.to
  const first = rows.findIndex(row => from <= row.to)
  const row = rows[first]
  const selectionEnd = Math.max(from, to - 1)
  const sameRow = selectionEnd <= row.to
  const column = cellAt(row, from)
  const sameColumn = sameRow && column === cellAt(row, selectionEnd)

  return {
    edit(command: SourceTableCommand): SourceEdit | undefined {
      if (command === 'delete-table') return {from: tableFrom, to: tableTo, text: '', selectFrom: tableFrom}
      if (!sameRow) return

      if (command === 'add-row') {
        if (rows.length - 1 >= maxRows) return
        const previous = rows[Math.max(first, 1)]
        const indent = previous.prefix.replace(/\|$/, '')
        const prefix = '\n' + indent + '|'
        const text = prefix + Array<string>(width).fill(blankCell).join('|') + '|'
        const selectFrom = previous.to + prefix.length + column * (blankCell.length + 1) + 1
        return {from: previous.to, to: previous.to, text, selectFrom}
      }

      if (command === 'delete-row') {
        if (first === 1) return
        if (first === 0) {
          const promoted = rows[2]
          if (!promoted) return
          return {from: tableFrom, to: promoted.to, text: promoted.text + '\n' + rows[1].text, selectFrom: tableFrom}
        }
        const from = rows[first - 1].to
        return {from, to: row.to, text: '', selectFrom: from}
      }

      const add = command === 'add-column'
      if (!sameColumn || (add ? width >= maxColumns : width <= 1)) return
      const changedRows = rows.map((row, index) => {
        const cells = row.cells.map(cell => cell.text)
        if (add) cells.splice(column + 1, 0, index === 1 ? ' --- ' : blankCell)
        else cells.splice(column, 1)
        return renderRow(row, cells, !add && column === 0)
      })
      const selectedLine = changedRows[first]
      const changedRow = splitTableRow({text: selectedLine, from: 0, to: selectedLine.length})
      const target = add ? column + 1 : Math.min(column, width - 2)
      const before = changedRows.slice(0, first).reduce((length, text) => length + text.length + 1, 0)
      const selectFrom = tableFrom + before + (changedRow?.cells[target]?.from ?? 0)
      return {from: tableFrom, to: tableTo, text: changedRows.join('\n'), selectFrom}
    },
  }
}
