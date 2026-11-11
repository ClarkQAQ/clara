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

test('自然语言标点、中文引号及连续输入', () => {
  expect(type('他说"你好"，她说\'好的\'。')).toBe('他说“你好”，她说‘好的’。')
  expect(type("It's a 'quote'...")).toBe('It’s a ‘quote’…')
  expect(type('从 a <-> b，x <= y，z >= y，x != z，下一步 ->，上一步 <-，说明--结束')).toBe(
    '从 a ↔ b，x ≤ y，z ≥ y，x ≠ z，下一步 →，上一步 ←，说明—结束',
  )
})

test('代码、链接和多重围栏保持原文', () => {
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
  expect(type('`x != y` 后面...')).toBe('`x != y` 后面…')
  expect(type('```\na != b\n```\n文字...')).toBe('```\na != b\n```\n文字…')
})

test('中间插入保持后续文字和光标位置', () => {
  expect(punctuate('前面...后面', 5)).toEqual({ value: '前面…后面', caret: 3 })
})
