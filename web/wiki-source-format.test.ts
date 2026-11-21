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

describe('Markdown 原文格式', () => {
  test('空选区插入标记并把光标放在标记中间', () => {
    const input = {value:'甲乙', from:1, to:1}
    const bold = format(input,'bold')
    expect(bold).toEqual({value:'甲****乙', from:3, to:3})
    expect(format(bold,'bold')).toEqual(input)
  })

  test('连续切换粗体和斜体时保留选中文字', () => {
    const input = {value:'前**正文**后', from:3, to:5}
    const both = format(input,'italic')
    expect(both).toEqual({value:'前***正文***后', from:4, to:6})
    const italic = format(both,'bold')
    expect(italic).toEqual({value:'前*正文*后', from:2, to:4})
    expect(format(italic,'italic')).toEqual({value:'前正文后', from:1, to:3})
  })

  test('选区覆盖现有标记时可以清除该标记', () => {
    const input = {value:'甲 __正文__ 乙', from:2, to:8}
    expect(format(input,'bold')).toEqual({value:'甲 正文 乙', from:2, to:4})
  })

  test('多行选区保留空行和行端空白', () => {
    const value = '  甲  \n\n乙  \n后续'
    const result = format({value, from:0, to:value.indexOf('后续')},'bold')
    expect(result.value).toBe('  **甲**  \n\n**乙**  \n后续')
    expect(result.value.slice(result.from,result.to)).toBe('甲**  \n\n**乙')
  })

  test('行内排版保留标题和列表的 Markdown 结构', () => {
    const value = '## 标题 ##\n- [ ] 任务'
    const range = {value, from:0, to:value.length}
    expect(format(range,'italic').value).toBe('## *标题* ##\n- [ ] *任务*')
  })

  test('半行选区切换列表而保留引用和缩进', () => {
    const value = '前文\n>   ## 准备\n>   结束\n后文'
    const result = format({value, from:value.indexOf('备'), to:value.indexOf('束')},'ordered')
    expect(result.value).toBe('前文\n>   1. 准备\n>   2. 结束\n后文')
    expect(result.value.slice(result.from,result.to)).toBe('备\n>   2. 结')
    expect(format(result,'ordered').value).toBe('前文\n>   准备\n>   结束\n后文')
  })

  test('选区尾端恰在下一行行首时只修改前面的行', () => {
    const value = '甲\n乙\n'
    expect(format({value, from:0, to:2},'bullet')).toEqual({value:'- 甲\n乙\n', from:2, to:4})
  })

  test('任务保留所属列表编号并可切换完成状态', () => {
    const value = '7. 准备'
    const task = format({value, from:value.length, to:value.length},'task')
    expect(task.value).toBe('7. [ ] 准备')
    const done = format(task,'task')
    expect(done.value).toBe('7. [x] 准备')
    expect(format(done,'task')).toEqual(task)
  })

  test('标题、普通段落和空行的光标保持可继续编辑', () => {
    const heading = format({value:'', from:0, to:0},'heading')
    expect(heading).toEqual({value:'## ', from:3, to:3})
    expect(format(heading,'heading')).toEqual({value:'', from:0, to:0})
    expect(format({value:'## 正文 ##', from:3, to:5},'paragraph')).toEqual({value:'正文', from:0, to:2})
  })

  test('引用保留原有结构且再次应用可以移除外层引用', () => {
    const value = '## 正文\n- 列表'
    const quoted = format({value, from:0, to:value.length},'quote')
    expect(quoted.value).toBe('> ## 正文\n> - 列表')
    expect(format(quoted,'quote').value).toBe(value)
  })

  test('代码块围栏避开已有反引号并可从块内移除', () => {
    const value = '前文\n\nlet fence = "```"\n下一行\n\n后文'
    const start = value.indexOf('let')
    const end = value.indexOf('\n\n后文')
    const code = format({value, from:start, to:end},'code')
    expect(code.value).toBe('前文\n\n````\nlet fence = "```"\n下一行\n````\n\n后文')
    expect(code.value.slice(code.from,code.to)).toBe('let fence = "```"\n下一行')
    expect(format({value:code.value, from:code.to, to:code.to},'code').value).toBe(value)
  })

  test('插入新内容块保留选区和半行处两侧文字', () => {
    const value = '先选这里，再继续\n末尾'
    const input = {value, from:1, to:5}
    const divider = format(input,'divider')
    expect(divider.value).toBe('先选这里，再继续\n\n---\n\n末尾')
    const table = '| 项目 |\n| --- |\n| 文本 |'
    const result = apply(input,insertWikiSourceBlock(input,table))
    expect(result.value).toBe('先选这里，再继续\n\n' + table + '\n\n末尾')
    expect(result.value.slice(result.from).startsWith('\n末尾')).toBe(true)
  })

  test('已有块间空行时，插入后的光标仍停在空行上', () => {
    const result = format({value:'正文\n\n后文', from:0, to:0},'divider')
    expect(result.value).toBe('正文\n\n---\n\n后文')
    expect(result.value.slice(result.from)).toBe('\n后文')
  })
})
