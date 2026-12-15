import { expect, test } from 'bun:test'
import type { EditorState } from 'prosemirror-state'
import type { EditorView } from 'prosemirror-view'
import { FileMarkdownSession } from './src/file-markdown-session'
import { fileMarkdownHeader } from './src/file-markdown-source'
import type { WikiSyncStatus } from './src/wiki-collaboration'
import { wikiSchema } from './src/wiki-document'

function open(markdown: string) {
  let status: WikiSyncStatus
  let draft: (() => string) | undefined
  const base = {revision:0n, markdown}
  const session = new FileMarkdownSession(wikiSchema, [], value => {status = value}, (write, dirty) => {
    draft = dirty ? write : undefined
  })
  const view = {
    state:session.state(base),
    updateState(state: EditorState) { this.state = state },
  }
  session.connect(view as EditorView, base)
  return {session, view, status:() => status, draft:() => draft?.()}
}

test('a visual edit preserves the BOM, front matter, CRLF and formatting of untouched blocks', async () => {
  const original = '\uFEFF---\r\nname: demo\r\n---\r\n\r\nFirst\r\n\r\n##  Kept ##\r\n'
  const {session, view, draft} = open(original)
  const initial = view.state
  expect(draft()).toBeUndefined()
  view.updateState(initial.apply(initial.tr.insertText('!', 6)))
  session.changed()
  const edited = original.replace('First','First!')
  expect(draft()).toBe(edited)
  await session.switchMode('source')
  expect(await session.markdown()).toBe(edited)
  const previous = view.state
  await session.switchMode('render')
  expect(view.state).toBe(previous)
  view.updateState(initial)
  session.changed()
  expect(draft()).toBeUndefined()
})

test('source edits survive repeated mode changes and reverting clears the draft', async () => {
  const {session, view, draft} = open('Original')
  await session.switchMode('source')
  session.editSource('## Edited\n\n$x$')
  await session.switchMode('render')
  expect(view.state.doc.firstChild?.type.name).toBe('heading')
  expect(view.state.doc.lastChild?.firstChild?.type.name).toBe('math_inline')
  expect(draft()).toBe('## Edited\n\n$x$')
  await session.switchMode('source')
  session.editSource('Original')
  await session.switchMode('render')
  expect(draft()).toBeUndefined()
  expect(await session.markdown()).toBe('Original')
})

test('syntax which cannot be round-tripped can still be edited as source', async () => {
  const original = '[label][target]\n\n[target]: /file'
  const {session, status, draft} = open(original)
  expect(status().previewOnly).toBe(true)
  expect(draft()).toBeUndefined()
  await session.switchMode('source')
  expect(status().source?.markdown).toBe(original)
  session.editSource('Plain')
  await session.switchMode('render')
  expect(status().previewOnly).toBe(false)
  expect(draft()).toBe('Plain')
})


test('file headers only read existing YAML fields and do not interpret horizontal rules as metadata', async () => {
  const original = '---\ntitle: Test\ndescription: "a: b"\ntags: [one, two]\nowner: me\n---\n\nText'
  expect(fileMarkdownHeader(original)).toMatchObject({title:'Test',description:'a: b',tags:['one','two']})
  expect(fileMarkdownHeader('---\nText\n---\nBody')).toBeUndefined()
  const {session, view, draft} = open('Text')
  view.updateState(view.state.apply(view.state.tr.insertText('!', 5)))
  session.changed()
  expect(draft()).toBe('Text!')
  await session.switchMode('source')
  session.editSource(original)
  await session.switchMode('render')
  expect(view.state.doc.textContent).toBe('Text')
  expect(await session.markdown()).toBe(original)
})
