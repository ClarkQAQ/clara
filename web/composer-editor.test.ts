import {expect, test} from 'bun:test'
import {undo} from 'prosemirror-history'
import {TextSelection, type EditorState} from 'prosemirror-state'
import {inlineText, textParts, type InlinePart} from './src/composer-content'
import {
  clipboardParts, composerClipboard, composerFragment, composerParts, composerState,
  insertParts, searchQuery, separateEdit, startSearch,
} from './src/composer-editor-state'
import {punctuationEdit} from './src/smart-punctuation'

const skill: InlinePart = {case: 'skill', value: {name: 'Go 项目起步', path: '/writing/go/SKILL.md', entryId: 'go'}}
const page: InlinePart = {case: 'wiki', value: {spaceId: 'work', pageId: 'intro', title: '介绍'}}
const chat: InlinePart = {case: 'chat', value: {conversationId: 'one', title: '季度报告'}}
const device: InlinePart = {case: 'device', value: {kind: 'desktop', id: 'device-1', name: '开发机'}}

function undoEdit(state: EditorState) {
  let result = state
  expect(undo(state, transaction => { result = state.apply(transaction) })).toBe(true)
  return result
}

test('a reference occupies one position between text runs, even next to another reference', () => {
  const left = '📝技能前面的文本'
  const right = '技能后面的文本\n'
  const original = composerState(composerFragment(textParts(left + right)), {from: left.length, to: left.length})
  const next = insertParts(original, [skill, page, skill])
  const parts = [...textParts(left), skill, page, skill, ...textParts(right)]
  expect(composerParts(next.doc.content)).toEqual(parts)
  expect(next.selection.from).toBe(left.length + 3)
  expect(next.doc.textContent).toBe(inlineText(parts))
  const deleted = next.apply(next.tr.delete(left.length + 1, left.length + 2))
  expect(composerParts(deleted.doc.content)).toEqual([...textParts(left), skill, skill, ...textParts(right)])
  const restored = undoEdit(deleted)
  expect(restored.doc.eq(next.doc)).toBe(true)
  expect(undoEdit(restored).doc.eq(original.doc)).toBe(true)
})

test('search uses the actual input range and replaces the original selection without retaining the query', () => {
  const original = composerState(composerFragment([...textParts('前文'), page, ...textParts('后文')]))
  const menu = startSearch(original, 2, 3, '$', true)!
  const input = menu.original.apply(menu.original.tr.insertText('$go'))
  expect(searchQuery(menu.original, input, menu.trigger)).toBe('go')
  const picked = insertParts(menu.original, [skill])
  expect(composerParts(picked.doc.content)).toEqual([...textParts('前文'), skill, ...textParts('后文')])
  expect(undoEdit(picked).doc.eq(original.doc)).toBe(true)
  const removed = input.apply(input.tr.delete(2, 3))
  expect(searchQuery(menu.original, removed, menu.trigger)).toBeUndefined()
})

test('the add menu ignores existing text and closes if typing moves outside the search', () => {
  const original = composerState(composerFragment(textParts('ababa')), {from: 2, to: 2})
  const search = original.apply(original.tr.insertText('ab'))
  expect(searchQuery(original, search, '')).toBe('ab')
  const moved = search.apply(search.tr.setSelection(TextSelection.create(search.doc, 0)))
  expect(searchQuery(original, moved, '')).toBeUndefined()
  const outside = search.apply(search.tr.insertText('!', 0))
  expect(searchQuery(original, outside, '')).toBeUndefined()
})

test('a chat picked via @ replaces the query with one undoable reference at the caret', () => {
  const original = composerState(composerFragment(textParts('参考 后续')))
  const menu = startSearch(original, 3, 3, '@', true)!
  const input = menu.original.apply(menu.original.tr.insertText('@季度'))
  expect(searchQuery(menu.original, input, menu.trigger)).toBe('季度')
  const picked = insertParts(menu.original, [chat])
  expect(composerParts(picked.doc.content)).toEqual([...textParts('参考 '), chat, ...textParts('后续')])
  expect(picked.selection.from).toBe(4)
  expect(undoEdit(picked).doc.eq(original.doc)).toBe(true)
})

test('command and add menu triggers respect the input context', () => {
  const state = composerState(composerFragment([skill, ...textParts('文 ')]))
  expect(startSearch(state, 0, 0, '@', true)?.priority).toBe('default')
  expect(startSearch(state, 1, 1, '@', true)).toBeUndefined()
  expect(startSearch(state, 2, 2, '@', true)).toBeUndefined()
  const mention = startSearch(state, 3, 3, '@', true)!
  expect(mention.priority).toBe('default')
  const query = state.apply(state.tr.insertText('@季度报告'))
  expect(searchQuery(mention.original, query, mention.trigger)).toBe('季度报告')
  expect(searchQuery(mention.original, state, mention.trigger)).toBeUndefined()
  expect(startSearch(state, 3, 3, '@', false)).toBeUndefined()
  expect(startSearch(state, 0, 0, '/', true)).toBeUndefined()
  expect(startSearch(composerState(composerFragment([])), 0, 0, '/', true)?.priority).toBe('commands')
})

test('plain text, internal references and malformed clipboard data paste predictably', () => {
  const parts = [skill, ...textParts(' 和\n'), page]
  const text = inlineText(parts)
  const clipboard = (payload: string) => ({getData: (type: string) => type === composerClipboard ? payload : text})
  expect(clipboardParts(clipboard(JSON.stringify(parts)), true)).toEqual(parts)
  expect(clipboardParts(clipboard(JSON.stringify(parts)), false)).toEqual(textParts(text))
  expect(clipboardParts(clipboard('{'), true)).toEqual(textParts(text))
  expect(clipboardParts(clipboard(JSON.stringify([page])), true)).toEqual(textParts(text))
  expect(clipboardParts({getData: () => '1\r\n\r\n2'}, false)).toEqual(textParts('1\n\n2'))
})

test('pasting into a temporary chat converts only chat references to titles', () => {
  const parts = [skill, chat, page, device]
  const clipboard = {getData: (type: string) => type === composerClipboard ? JSON.stringify(parts) : inlineText(parts)}
  expect(clipboardParts(clipboard, true, true)).toEqual(parts)
  expect(clipboardParts(clipboard, true, false)).toEqual([skill, ...textParts('季度报告'), page, device])
  expect(clipboardParts(clipboard, false)).toEqual(textParts(inlineText(parts)))
})

test('device mentions replace the search and remain atomic beside other references', () => {
  const original = composerState(composerFragment(textParts('在 工作')))
  const menu = startSearch(original, 2, 2, '@', true)!
  const query = menu.original.apply(menu.original.tr.insertText('@开发'))
  expect(searchQuery(menu.original, query, menu.trigger)).toBe('开发')
  const picked = insertParts(menu.original, [device, skill])
  expect(composerParts(picked.doc.content)).toEqual([...textParts('在 '), device, skill, ...textParts('工作')])
  expect(picked.selection.from).toBe(4)
  const removed = picked.apply(picked.tr.delete(2, 3))
  expect(composerParts(removed.doc.content)).toEqual([...textParts('在 '), skill, ...textParts('工作')])
  expect(undoEdit(removed).doc.eq(picked.doc)).toBe(true)
})

test('smart punctuation and undo only affect the text after a reference', () => {
  const typed = composerState(composerFragment([skill, ...textParts('...')]))
  const caret = typed.selection.from
  const edit = punctuationEdit(typed.doc.textBetween(0, caret, '', '\uFFFC'))!
  const changed = separateEdit(typed, typed.tr.insertText(edit.text, edit.from, caret))
  expect(composerParts(changed.doc.content)).toEqual([skill, ...textParts('…')])
  expect(undoEdit(changed).doc.eq(typed.doc)).toBe(true)
})
