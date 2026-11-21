import { expect, test } from 'bun:test'
import { parseWikiMarkdown, updateWikiSource } from './src/wiki-document'

test('保留 Markdown 原文的换行格式', () => {
  const markdown = '标题\r\n正文\n说明\r\n'
  expect(updateWikiSource(markdown, '标题\n正文\n说明\n')).toBe(markdown)
  expect(updateWikiSource(markdown, '标题\n新增\n正文\n说明\n')).toBe('标题\r\n新增\r\n正文\n说明\r\n')
  expect(updateWikiSource(markdown, '标题\n说明\n')).toBe('标题\r\n说明\r\n')
  expect(updateWikiSource(markdown, '')).toBe('')
})

test('渲染 Markdown 图片替代文字时还原字符转义', () => {
  const markdown = '![图片\\[1\\].png](</api/knowledge/spaces/space/pages/page/attachments/image>)'
  expect(parseWikiMarkdown(markdown).firstChild?.firstChild?.attrs.alt).toBe('图片[1].png')
})
