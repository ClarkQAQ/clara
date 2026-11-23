import { expect, test } from 'bun:test'
import { punctuate } from './src/smart-punctuation'

function type(text: string) {
  let value = ''
  for (const letter of text) {
    value += letter
    value = punctuate(value, value.length)?.value ?? value
  }
  return value
}

test('converts natural-language punctuation, Chinese quotation marks, and consecutive typing', () => {
  expect(type('\u4ED6\u8BF4"\u4F60\u597D"\uFF0C\u5979\u8BF4\'\u597D\u7684\'\u3002')).toBe('\u4ED6\u8BF4“\u4F60\u597D”\uFF0C\u5979\u8BF4‘\u597D\u7684’\u3002')
  expect(type("It's a 'quote'...")).toBe('It’s a ‘quote’…')
  expect(type('\u4ECE a <-> b\uFF0Cx <= y\uFF0Cz >= y\uFF0Cx != z\uFF0C\u4E0B\u4E00\u6B65 ->\uFF0C\u4E0A\u4E00\u6B65 <-\uFF0C\u8BF4\u660E--\u7ED3\u675F')).toBe(
    '\u4ECE a ↔ b\uFF0Cx ≤ y\uFF0Cz ≥ y\uFF0Cx ≠ z\uFF0C\u4E0B\u4E00\u6B65 →\uFF0C\u4E0A\u4E00\u6B65 ←\uFF0C\u8BF4\u660E—\u7ED3\u675F',
  )
})

test('leaves code, links, and multiple fenced blocks unchanged', () => {
  for (const text of [
    '`x != y`',
    '``a ` b != c``',
    '```js\nconst x = "value";\na != b\n```',
    '````\n```\nx != y\n````',
    '~~~\na -> b\n~~~',
    'https://example.test/a->',
    'www.example.test/a!=',
    '    a != b',
    'const x = "hello"',
  ])
    expect(type(text)).toBe(text)
  expect(type('`x != y` \u540E\u9762...')).toBe('`x != y` \u540E\u9762…')
  expect(type('```\na != b\n```\n\u6587\u5B57...')).toBe('```\na != b\n```\n\u6587\u5B57…')
})

test('inserting punctuation preserves following text and the caret position', () => {
  expect(punctuate('\u524D\u9762...\u540E\u9762', 5)).toEqual({ value: '\u524D\u9762…\u540E\u9762', caret: 3 })
})
