import { expect, test } from 'bun:test'
import { parseWikiMarkdown } from './src/wiki-document'
import { findWikiSourceTable, type SourceTableCommand } from './src/wiki-source-table'

function editTable(value: string, selected: string, command: SourceTableCommand) {
  const from = value.indexOf(selected)
  const edit = findWikiSourceTable({value, from, to: from + selected.length})?.edit(command)
  if (!edit) throw new Error('The source table cannot be edited')
  return {value: value.slice(0, edit.from) + edit.text + value.slice(edit.to), edit}
}

const head = '| A | B |\n| :--- | ---: |'
const body = '| a\\|b | **\u539F\u6587** |\n| \u7B2C\u4E8C\u884C | \u6700\u540E\u4E00\u683C |'
const table = head + '\n' + body
const before = '\u524D\u6587  \n\n'
const after = '\n\n\u540E\u6587  \n'

test('inserts a column while preserving escapes, alignment, and surrounding source', () => {
  const {value, edit} = editTable(before + table + after, 'a\\|b', 'add-column')
  expect(value).toBe(before + '| A |   | B |\n| :--- | --- | ---: |\n| a\\|b |   | **\u539F\u6587** |\n| \u7B2C\u4E8C\u884C |   | \u6700\u540E\u4E00\u683C |' + after)
  expect(edit.selectFrom).toBe(value.indexOf('|   |', value.indexOf('a\\|b')) + 1)
})

test('keeps remaining columns renderable after deleting a column', () => {
  const {value} = editTable(table, '**\u539F\u6587**', 'delete-column')
  expect(value).toBe('| A |\n| :--- |\n| a\\|b |\n| \u7B2C\u4E8C\u884C |')
  expect(parseWikiMarkdown(value).firstChild?.firstChild?.childCount).toBe(1)
})

test('edits rows without outer pipe characters', () => {
  const table = 'A | B | C\n--- | --- | ---\na | > \u793A\u4F8B | c'
  const added = editTable(table, ' C', 'add-column').value
  expect(parseWikiMarkdown(added).firstChild?.firstChild?.childCount).toBe(4)
  const removed = editTable(table, 'A', 'delete-column').value
  expect(parseWikiMarkdown(removed).firstChild?.type.name).toBe('table')
  expect(removed).toContain('> \u793A\u4F8B | c')
})

test('preserves the heading separator while inserting and deleting rows', () => {
  const value = before + table + after
  const added = editTable(value, '\u6700\u540E\u4E00\u683C', 'add-row')
  expect(added.value).toBe(before + table + '\n|   |   |' + after)
  expect(added.value[added.edit.selectFrom!]).toBe(' ')
  expect(editTable(value, '\u539F\u6587', 'delete-row').value).toBe(before + head + '\n| \u7B2C\u4E8C\u884C | \u6700\u540E\u4E00\u683C |' + after)
  expect(editTable(value, 'A', 'delete-row').value).toBe(before + '| a\\|b | **\u539F\u6587** |\n| :--- | ---: |\n| \u7B2C\u4E8C\u884C | \u6700\u540E\u4E00\u683C |' + after)
  expect(editTable(head, 'A', 'add-row').value).toBe(head + '\n|   |   |')
})

test('deletes a table without changing surrounding paragraphs', () => {
  expect(editTable(before + table + after, 'a\\|b', 'delete-table').value).toBe(before + after)
})

test('disables structural editing outside the selection or in fenced, nested, or ragged tables', () => {
  for (const value of [
    '```md\n' + table + '\n```',
    table.split('\n').map(line => '> ' + line).join('\n'),
    '- \u9879\u76EE\n\n' + table.split('\n').map(line => '  ' + line).join('\n'),
    table + '\n\u6CA1\u6709\u660E\u786E\u5206\u9694\u7684\u6BB5\u843D',
    head + '\n| \u8FC7\u5C11 |',
  ]) {
    const from = value.indexOf('A')
    expect(findWikiSourceTable({value, from, to: from + 1})).toBeUndefined()
  }
  const value = before + table + after
  expect(findWikiSourceTable({value, from: 0, to: value.indexOf('A')})).toBeUndefined()
})

test('keeps at least one row and column and edits only the selected column', () => {
  const single = '| A |\n| --- |'
  const context = findWikiSourceTable({value: single, from: 2, to: 2})
  expect(context?.edit('delete-row')).toBeUndefined()
  expect(context?.edit('delete-column')).toBeUndefined()
  expect(context?.edit('delete-table')).toBeDefined()

  const selected = findWikiSourceTable({value: table, from: table.indexOf('A'), to: table.indexOf('B') + 1})
  expect(selected?.edit('add-column')).toBeUndefined()
  expect(selected?.edit('delete-column')).toBeUndefined()
  expect(selected?.edit('add-row')).toBeDefined()
})
