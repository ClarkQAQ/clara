import { expect, test } from 'bun:test'
import { parseWikiMarkdown, updateWikiSource } from './src/wiki-document'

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
