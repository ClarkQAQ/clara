import { expect, test } from 'bun:test'
import { parseWikiMarkdown, serializeWikiMarkdown, updateWikiSource } from './src/wiki-document'

test('preserves line endings in Markdown source', () => {
  const markdown = '\u6807\u9898\r\n\u6B63\u6587\n\u8BF4\u660E\r\n'
  expect(updateWikiSource(markdown, '\u6807\u9898\n\u6B63\u6587\n\u8BF4\u660E\n')).toBe(markdown)
  expect(updateWikiSource(markdown, '\u6807\u9898\n\u65B0\u589E\n\u6B63\u6587\n\u8BF4\u660E\n')).toBe('\u6807\u9898\r\n\u65B0\u589E\r\n\u6B63\u6587\n\u8BF4\u660E\r\n')
  expect(updateWikiSource(markdown, '\u6807\u9898\n\u8BF4\u660E\n')).toBe('\u6807\u9898\r\n\u8BF4\u660E\r\n')
  expect(updateWikiSource(markdown, '')).toBe('')
})

test('restores escaped characters when rendering Markdown image alt text', () => {
  const markdown = '![\u56FE\u7247\\[1\\].png](</api/knowledge/spaces/space/pages/page/attachments/image>)'
  expect(parseWikiMarkdown(markdown).firstChild?.firstChild?.attrs.alt).toBe('\u56FE\u7247[1].png')
})

test('math, footnotes, diagrams and table cells round trip as structured Markdown', () => {
  const source = [
    'Text $x^2$ with a note[^a].',
    '$$\n\\int_0^1 x\\,dx\n$$',
    '~~~mermaid\nflowchart LR\n A --> B\n~~~',
    '| left | right |\n| :-- | --: |\n| $a+b$ | see[^a] |',
    '[^a]: See **note**.\n\n    Another paragraph.',
  ].join('\n\n')
  const doc = parseWikiMarkdown(source)
  expect(doc.children.map(child => child.type.name)).toEqual(['paragraph','math_block','code_block','table','footnote'])
  expect(doc.firstChild?.child(1).attrs.latex).toBe('x^2')
  expect(doc.lastChild?.attrs.label).toBe('a')
  expect(parseWikiMarkdown(serializeWikiMarkdown(doc)).eq(doc)).toBe(true)
})

test('prices and inline code are not interpreted as equations', () => {
  const doc = parseWikiMarkdown('Costs $5 and $10. `$x$`')
  expect(doc.textContent).toBe('Costs $5 and $10. $x$')
})
