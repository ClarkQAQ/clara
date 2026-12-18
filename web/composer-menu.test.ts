import { expect, test } from 'bun:test'
import { composerMenu, sourceMode, type ComposerSource } from './src/composer-menu'

const sections = {
  attachments: ['上传'], files: ['报告.pdf'], chats: ['讨论'], commands: ['选择模型'], skills: ['起步', '设计'],
  spaces: ['资料库'], pages: ['入门指南'], devices: ['开发机', '笔记本'],
}

const sources: ComposerSource[] = ['files', 'chats', 'pages', 'spaces', 'devices', 'skills']

test('spaces, devices and skills load before a query, and skill completion never fetches other groups', () => {
  expect(sources.map(kind => sourceMode('default', undefined, '', kind)))
    .toEqual(['off', 'off', 'off', 'preview', 'preview', 'preview'])
  expect(sources.map(kind => sourceMode('default', undefined, '查询', kind))).toEqual(sources.map(() => 'preview'))
  expect(sources.map(kind => sourceMode('skills', undefined, '开发', kind)))
    .toEqual(['off', 'off', 'off', 'off', 'off', 'list'])
  expect(sourceMode('commands', undefined, '开发', 'devices')).toBe('off')
})

test('typing in an expanded group only loads its own results', () => {
  for (const source of sources) {
    for (const kind of sources) {
      expect(sourceMode('default', source, '新词', kind)).toBe(source === kind ? 'list' : 'off')
    }
  }
  expect(sourceMode('default', 'pages', '', 'pages')).toBe('off')
  expect(sourceMode('default', 'devices', '', 'devices')).toBe('list')
})

test('matching files, chats and pages have independent headings outside keyboard order', () => {
  const {groups, options, rows} = composerMenu('default', sections)
  expect(groups.map(group => group.label)).toEqual(['附件', '文件', '聊天', '页面', '资料空间', '设备', '操作', '技能'])
  expect(options.map(({item}) => item)).toEqual(['上传', '报告.pdf', '讨论', '入门指南', '资料库', '开发机', '笔记本', '选择模型', '起步', '设计'])
  expect(options.map(({row}) => row)).toEqual([1, 3, 5, 7, 9, 11, 12, 14, 16, 17])
  expect(rows).toBe(18)
  expect(composerMenu('default', {...sections, devices: []}).groups.some(group => group.kind === 'devices')).toBe(false)
})

test('the shared search prompt takes a row but never receives keyboard selection', () => {
  const empty = {...sections, files: [], chats: [], pages: []}
  const {groups, options} = composerMenu('default', empty, '输入内容以搜索文件、聊天或页面')
  expect(groups[1]).toMatchObject({label: '文件、聊天和页面', top: 2, hint: '输入内容以搜索文件、聊天或页面'})
  expect(options[1]).toEqual({item: '资料库', row: 5})
  expect(composerMenu('default', empty).groups[1].kind).toBe('spaces')
})

test('expanded results only include the active source, even if its query becomes empty', () => {
  for (const source of sources) {
    const {groups, options} = composerMenu('default', sections, '搜索', source)
    expect(groups.map(g => g.label)).toEqual([''])
    expect(options.map(option => option.item)).toEqual(sections[source])
    expect(composerMenu('default', {...sections, [source]: []}, '搜索', source).rows).toBe(0)
  }
})

test('the skill trigger has no group heading and never falls back to commands or uploads', () => {
  const {groups, options, rows} = composerMenu('skills', sections)
  expect(groups.map(group => group.label)).toEqual([''])
  expect(options).toEqual([{item: '起步', row: 0}, {item: '设计', row: 1}])
  expect(rows).toBe(2)
  expect(composerMenu('skills', {...sections, skills: []})).toEqual({groups: [], options: [], rows: 0})
})

test('slash commands stay first and do not add wiki results', () => {
  const menu = composerMenu('commands', sections)
  expect(menu.groups.map(group => group.label)).toEqual(['操作', '附件', '技能'])
  expect(menu.options[0].item).toBe('选择模型')
})
