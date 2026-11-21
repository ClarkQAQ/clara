import { expect, test } from 'bun:test'
import { parseWikiMarkdown } from './src/wiki-document'
import { findWikiSourceTable, type SourceTableCommand } from './src/wiki-source-table'

function editTable(value: string, selected: string, command: SourceTableCommand) {
  const from = value.indexOf(selected)
  const edit = findWikiSourceTable({value, from, to: from + selected.length})?.edit(command)
  if (!edit) throw new Error('无法编辑原文表格')
  return {value: value.slice(0, edit.from) + edit.text + value.slice(edit.to), edit}
}

const head = '| A | B |\n| :--- | ---: |'
const body = '| a\\|b | **原文** |\n| 第二行 | 最后一格 |'
const table = head + '\n' + body
const before = '前文  \n\n'
const after = '\n\n后文  \n'

test('原文表格在选中的列后插入，保留转义、对齐和周围原文', () => {
  const {value, edit} = editTable(before + table + after, 'a\\|b', 'add-column')
  expect(value).toBe(before + '| A |   | B |\n| :--- | --- | ---: |\n| a\\|b |   | **原文** |\n| 第二行 |   | 最后一格 |' + after)
  expect(edit.selectFrom).toBe(value.indexOf('|   |', value.indexOf('a\\|b')) + 1)
})

test('原文表格删除列时保留剩余列并可继续渲染', () => {
  const {value} = editTable(table, '**原文**', 'delete-column')
  expect(value).toBe('| A |\n| :--- |\n| a\\|b |\n| 第二行 |')
  expect(parseWikiMarkdown(value).firstChild?.firstChild?.childCount).toBe(1)
})

test('原文表格可编辑没有外侧管道的行', () => {
  const table = 'A | B | C\n--- | --- | ---\na | > 示例 | c'
  const added = editTable(table, ' C', 'add-column').value
  expect(parseWikiMarkdown(added).firstChild?.firstChild?.childCount).toBe(4)
  const removed = editTable(table, 'A', 'delete-column').value
  expect(parseWikiMarkdown(removed).firstChild?.type.name).toBe('table')
  expect(removed).toContain('> 示例 | c')
})

test('添加和删除原文表格行时保留表头分隔行', () => {
  const value = before + table + after
  const added = editTable(value, '最后一格', 'add-row')
  expect(added.value).toBe(before + table + '\n|   |   |' + after)
  expect(added.value[added.edit.selectFrom!]).toBe(' ')
  expect(editTable(value, '原文', 'delete-row').value).toBe(before + head + '\n| 第二行 | 最后一格 |' + after)
  expect(editTable(value, 'A', 'delete-row').value).toBe(before + '| a\\|b | **原文** |\n| :--- | ---: |\n| 第二行 | 最后一格 |' + after)
  expect(editTable(head, 'A', 'add-row').value).toBe(head + '\n|   |   |')
})

test('删除当前原文表格不改写周围段落', () => {
  expect(editTable(before + table + after, 'a\\|b', 'delete-table').value).toBe(before + after)
})

test('选区越界、围栏代码、嵌套表和不规则行禁用结构编辑', () => {
  for (const value of [
    '```md\n' + table + '\n```',
    table.split('\n').map(line => '> ' + line).join('\n'),
    '- 项目\n\n' + table.split('\n').map(line => '  ' + line).join('\n'),
    table + '\n没有明确分隔的段落',
    head + '\n| 过少 |',
  ]) {
    const from = value.indexOf('A')
    expect(findWikiSourceTable({value, from, to: from + 1})).toBeUndefined()
  }
  const value = before + table + after
  expect(findWikiSourceTable({value, from: 0, to: value.indexOf('A')})).toBeUndefined()
})

test('原文表格仍保留至少一行一列，每次列编辑只作用于一个单元格所在列', () => {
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
