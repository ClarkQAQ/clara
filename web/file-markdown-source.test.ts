import { expect, test } from 'bun:test'
import { EditorState } from 'prosemirror-state'
import { openFileMarkdown } from './src/file-markdown-source'
import { parseWikiMarkdown, wikiSchema } from './src/wiki-document'

test('changes in separated Markdown blocks preserve source spelling and spacing between them', () => {
  const original = '##  First ##\n\n\nMiddle &amp; exact  \nsoft line\n\nLast\n'
  const markdown = openFileMarkdown(original)
  const editor = EditorState.create({doc: markdown.doc})
  const change = editor.tr.insertText('Changed', 1, 6)
  change.insertText(' paragraph', change.doc.content.size - 1)
  expect(markdown.write(change.doc)).toBe('## Changed\n\n\nMiddle &amp; exact  \nsoft line\n\nLast paragraph\n')
  expect(markdown.write(markdown.doc)).toBe(original)
})

test('new Markdown blocks stay separate when the original uses adjacent block syntax', () => {
  const markdown = openFileMarkdown('# First\nSecond\n')
  const state = EditorState.create({doc: markdown.doc})
  const paragraph = wikiSchema.nodes.paragraph.create(null, wikiSchema.text('Inserted'))
  const next = state.tr.insert(markdown.doc.firstChild!.nodeSize, paragraph).doc
  const result = markdown.write(next)
  expect(result).toBe('# First\n\nInserted\n\nSecond\n')
  expect(parseWikiMarkdown(result).eq(next)).toBe(true)
})

test('all blank Markdown and loss-prone syntax remain accessible in source mode', () => {
  const markdown = openFileMarkdown('\n  \n')
  const editor = EditorState.create({doc: markdown.doc})
  expect(markdown.write(markdown.doc)).toBe('\n  \n')
  expect(markdown.write(editor.tr.insertText('First').doc)).toBe('First\n\n  \n')
  expect(() => openFileMarkdown('[first]\n\n[first]: /reference\n')).toThrow()
  expect(() => openFileMarkdown('---\nname: Document\n---\n\nText')).toThrow()
  expect(() => openFileMarkdown('Text before <!-- comment -->')).toThrow()
  expect(() => openFileMarkdown('|a|b|\n|:-|--:|\n| x | y | extra |\n')).toThrow()
  expect(() => openFileMarkdown('| a | b |\n| - | - |\n| x | y |\n')).not.toThrow()
})

test('deleting a middle block leaves neighboring blocks and their source spelling intact', () => {
  const markdown = openFileMarkdown('# First ##\n\nMiddle\n\nLast &amp; exact\n')
  const editor = EditorState.create({doc: markdown.doc})
  const first = markdown.doc.firstChild!.nodeSize
  const next = editor.tr.delete(first, first + markdown.doc.child(1).nodeSize).doc
  const output = markdown.write(next)
  expect(output).toBe('# First ##\n\n\n\nLast &amp; exact\n')
  expect(parseWikiMarkdown(output).eq(next)).toBe(true)
})

for (const source of ['* First\n\n- Second\n', '1. First\n\n1) Second\n']) {
  test('editing a list preserves its delimiter beside a different list: ' + source[0], () => {
    const markdown = openFileMarkdown(source)
    const editor = EditorState.create({doc: markdown.doc})
    const secondText = markdown.doc.firstChild!.nodeSize + 3
    const next = editor.tr.insertText('Edited ', secondText).doc
    const result = markdown.write(next)
    expect(result).toBe(source.replace('Second', 'Edited Second'))
    expect(parseWikiMarkdown(result).eq(next)).toBe(true)
  })
}
