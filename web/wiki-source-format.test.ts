import { describe, expect, test } from 'bun:test'
import { formatWikiSource, insertWikiSourceBlock, type SourceEdit, type SourceFormatCommand, type SourceRange } from './src/wiki-source-format'

function apply({value}: SourceRange, edit: SourceEdit): SourceRange {
  const next = value.slice(0,edit.from) + edit.text + value.slice(edit.to)
  const from = edit.selectFrom ?? edit.from + edit.text.length
  return {value:next, from, to:edit.selectTo ?? from}
}

function format(range: SourceRange, command: SourceFormatCommand) {
  return apply(range,formatWikiSource(range,command))
}

describe('Markdown source formatting', () => {
  test('adds delimiters around an empty selection and leaves the caret inside', () => {
    const input = {value:'\u7532\u4E59', from:1, to:1}
    const bold = format(input,'bold')
    expect(bold).toEqual({value:'\u7532****\u4E59', from:3, to:3})
    expect(format(bold,'bold')).toEqual(input)
  })

  test('preserves selected text when bold and italic are toggled in sequence', () => {
    const input = {value:'\u524D**\u6B63\u6587**\u540E', from:3, to:5}
    const both = format(input,'italic')
    expect(both).toEqual({value:'\u524D***\u6B63\u6587***\u540E', from:4, to:6})
    const italic = format(both,'bold')
    expect(italic).toEqual({value:'\u524D*\u6B63\u6587*\u540E', from:2, to:4})
    expect(format(italic,'italic')).toEqual({value:'\u524D\u6B63\u6587\u540E', from:1, to:3})
  })

  test('clears existing delimiters when the selection includes them', () => {
    const input = {value:'\u7532 __\u6B63\u6587__ \u4E59', from:2, to:8}
    expect(format(input,'bold')).toEqual({value:'\u7532 \u6B63\u6587 \u4E59', from:2, to:4})
  })

  test('preserves blank lines and trailing whitespace across multiple lines', () => {
    const value = '  \u7532  \n\n\u4E59  \n\u540E\u7EED'
    const result = format({value, from:0, to:value.indexOf('\u540E\u7EED')},'bold')
    expect(result.value).toBe('  **\u7532**  \n\n**\u4E59**  \n\u540E\u7EED')
    expect(result.value.slice(result.from,result.to)).toBe('\u7532**  \n\n**\u4E59')
  })

  test('preserves heading and list structure during inline formatting', () => {
    const value = '## \u6807\u9898 ##\n- [ ] \u4EFB\u52A1'
    const range = {value, from:0, to:value.length}
    expect(format(range,'italic').value).toBe('## *\u6807\u9898* ##\n- [ ] *\u4EFB\u52A1*')
  })

  test('preserves blockquotes and indentation when toggling a partial list selection', () => {
    const value = '\u524D\u6587\n>   ## \u51C6\u5907\n>   \u7ED3\u675F\n\u540E\u6587'
    const result = format({value, from:value.indexOf('\u5907'), to:value.indexOf('\u675F')},'ordered')
    expect(result.value).toBe('\u524D\u6587\n>   1. \u51C6\u5907\n>   2. \u7ED3\u675F\n\u540E\u6587')
    expect(result.value.slice(result.from,result.to)).toBe('\u5907\n>   2. \u7ED3')
    expect(format(result,'ordered').value).toBe('\u524D\u6587\n>   \u51C6\u5907\n>   \u7ED3\u675F\n\u540E\u6587')
  })

  test('formats only the preceding line when the selection ends at the next line start', () => {
    const value = '\u7532\n\u4E59\n'
    expect(format({value, from:0, to:2},'bullet')).toEqual({value:'- \u7532\n\u4E59\n', from:2, to:4})
  })

  test('keeps a task list number and toggles the checkbox', () => {
    const value = '7. \u51C6\u5907'
    const task = format({value, from:value.length, to:value.length},'task')
    expect(task.value).toBe('7. [ ] \u51C6\u5907')
    const done = format(task,'task')
    expect(done.value).toBe('7. [x] \u51C6\u5907')
    expect(format(done,'task')).toEqual(task)
  })

  test('keeps heading text, ordinary paragraphs, and empty-line caret positions editable', () => {
    const heading = format({value:'', from:0, to:0},'heading')
    expect(heading).toEqual({value:'## ', from:3, to:3})
    expect(format(heading,'heading')).toEqual({value:'', from:0, to:0})
    expect(format({value:'## \u6B63\u6587 ##', from:3, to:5},'paragraph')).toEqual({value:'\u6B63\u6587', from:0, to:2})
  })

  test('preserves blockquote structure and removes its outer level when toggled again', () => {
    const value = '## \u6B63\u6587\n- \u5217\u8868'
    const quoted = format({value, from:0, to:value.length},'quote')
    expect(quoted.value).toBe('> ## \u6B63\u6587\n> - \u5217\u8868')
    expect(format(quoted,'quote').value).toBe(value)
  })

  test('uses fences that do not conflict with existing code and removes them when toggled again', () => {
    const value = '\u524D\u6587\n\nlet fence = "```"\n\u4E0B\u4E00\u884C\n\n\u540E\u6587'
    const start = value.indexOf('let')
    const end = value.indexOf('\n\n\u540E\u6587')
    const code = format({value, from:start, to:end},'code')
    expect(code.value).toBe('\u524D\u6587\n\n````\nlet fence = "```"\n\u4E0B\u4E00\u884C\n````\n\n\u540E\u6587')
    expect(code.value.slice(code.from,code.to)).toBe('let fence = "```"\n\u4E0B\u4E00\u884C')
    expect(format({value:code.value, from:code.to, to:code.to},'code').value).toBe(value)
  })

  test('inserts blocks while preserving the selection and surrounding partial lines', () => {
    const value = '\u5148\u9009\u8FD9\u91CC\uFF0C\u518D\u7EE7\u7EED\n\u672B\u5C3E'
    const input = {value, from:1, to:5}
    const divider = format(input,'divider')
    expect(divider.value).toBe('\u5148\u9009\u8FD9\u91CC\uFF0C\u518D\u7EE7\u7EED\n\n---\n\n\u672B\u5C3E')
    const table = '| \u9879\u76EE |\n| --- |\n| \u6587\u672C |'
    const result = apply(input,insertWikiSourceBlock(input,table))
    expect(result.value).toBe('\u5148\u9009\u8FD9\u91CC\uFF0C\u518D\u7EE7\u7EED\n\n' + table + '\n\n\u672B\u5C3E')
    expect(result.value.slice(result.from).startsWith('\n\u672B\u5C3E')).toBe(true)
  })

  test('keeps the caret after the inserted block when blank lines already exist', () => {
    const result = format({value:'\u6B63\u6587\n\n\u540E\u6587', from:0, to:0},'divider')
    expect(result.value).toBe('\u6B63\u6587\n\n---\n\n\u540E\u6587')
    expect(result.value.slice(result.from)).toBe('\n\u540E\u6587')
  })
})
