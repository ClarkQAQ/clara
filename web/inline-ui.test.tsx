import { expect, test } from 'bun:test'
import { renderToStaticMarkup } from 'react-dom/server'
import InlineUI from './src/inline-ui'

function render(node: unknown, onAppend?: (text: string) => void) {
  const source = typeof node === 'string' ? node : JSON.stringify(node)
  return renderToStaticMarkup(<InlineUI source={source} onAppend={onAppend} fallback={<pre>源码</pre>} />)
}

test('inline UI preserves nested layout, metrics, progress and table data as text', () => {
  const html = render({type: 'stack', children: [
    {type: 'row', children: [{type: 'heading', text: '报告'}, {type: 'badge', text: '最新'}]},
    {type: 'text', text: '<button>详情</button>'},
    {type: 'divider'},
    {type: 'grid', columns: 2, children: [
      {type: 'metric', label: '新增', value: 0, change: '-2%'},
      {type: 'metric', label: '总计', value: '8 万'},
    ]},
    {type: 'progress', label: '进度', value: 50.5},
    {type: 'table', columns: ['项目', '数量'], rows: [['项目 A', 15]]},
  ]})
  expect(html).toContain('<h3>报告</h3>')
  expect(html).toContain('最新')
  expect(html).toContain('&lt;button&gt;详情&lt;/button&gt;')
  expect(html).toContain('<strong>0</strong>')
  expect(html).toContain('-2%')
  expect(html).toContain('8 万')
  expect(html).toContain('aria-label="进度" value="50.5" max="100"')
  expect(html).toContain('<td>项目 A</td><td>15</td>')
})

test('charts provide selectable data for each label, including zero, signed and constant values', () => {
  for (const kind of ['bar', 'line', 'pie', 'donut']) {
    for (const values of [[0], [0, 0], [4, 4], [0, 0.5, 8], ...(['line', 'bar'].includes(kind) ? [[-2, 0, 4]] : [])]) {
      const labels = values.map((_, i) => '分组' + i)
      const html = render({type: 'chart', kind, labels, values})
      expect(html).toContain('<svg')
      expect(html).not.toMatch(/NaN|Infinity/)
      expect(html.match(/<button /g)).toHaveLength(labels.length)
      expect(html.match(/aria-pressed="true"/g)).toHaveLength(1)
      for (const label of labels) expect(html).toContain(label)
    }
  }
})

test('forms render every field and keep draft actions disabled without a composer', () => {
  const node = {type: 'stack', children: [
    {type: 'button', label: '继续', prompt: '下一步'},
    {type: 'form', title: '新建活动', submit: '填写草稿', fields: [
      {type: 'text', label: '地点', required: true}, {type: 'date', label: '日期'},
      {type: 'number', label: '人数', min: 1}, {type: 'range', label: '时长', min: 2, max: 12, step: 2},
      {type: 'select', label: '主题', options: ['旅行', '音乐']},
      {type: 'multiselect', label: '参与者', options: ['小明', '小李']},
    ]},
  ]}
  expect(render(node).match(/ disabled=""/g)).toHaveLength(2)
  const html = render(node, () => { throw new Error('render triggered a draft action') })
  expect(html).not.toContain(' disabled=')
  expect(html).toContain('type="reset"')
  expect(html).toContain('填写草稿')
  expect(html).toContain('required=""')
  expect(html).toContain('type="date"')
  expect(html).toContain('type="number"')
  expect(html).toContain('min="2" max="12" step="2"')
  expect(html).toContain('<option>音乐</option>')
  expect(html).toContain('role="combobox"')
})

test('invalid content falls back as one block without rendering partial controls', () => {
  for (const node of [
    '{', null, [], {}, {type: 'unknown'}, {type: 'text', text: {}}, {type: 'metric', label: '数量', value: false},
    {type: 'stack', children: [{type: 'button', label: '继续'}, null]},
    {type: 'grid', columns: -1, children: [{type: 'divider'}]}, {type: 'progress', label: '进度', value: 120},
    {type: 'table', columns: ['名称'], rows: [['A', 1]]}, {type: 'table', columns: ['名称'], rows: [[{}]]},
    {type: 'chart', kind: 'pie', labels: ['A'], values: [-1]}, {type: 'chart', kind: 'line', labels: ['A'], values: []},
    {type: 'button', label: '动作', prompt: 2}, {type: 'form', fields: [{type: 'select', label: '项目'}]},
    {type: 'form', fields: [{type: 'range', label: '长度', min: 5, max: 2}]},
    {type: 'form', fields: [{type: 'number', label: '数量', step: 0}]},
    {type: 'form', fields: [{type: 'unknown', label: '数量'}]},
  ]) expect(render(node)).toBe('<pre>源码</pre>')
})
