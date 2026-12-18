import { expect, spyOn, test } from 'bun:test'
import type { LibraryNode } from './src/library-nodes'

async function loadLibrary() {
  const location = Object.getOwnPropertyDescriptor(globalThis, 'location')
  try {
    Object.defineProperty(globalThis, 'location', {configurable: true, value: {origin: 'https://clara.test'}})
    const {composerFileResults, resolveSelection} = await import('./src/composer-library')
    const {api} = await import('./src/api')
    const {projectAttachment} = await import('./src/library-nodes')
    return {composerFileResults, projectAttachment, resolveSelection, api}
  } finally {
    if (location) Object.defineProperty(globalThis, 'location', location)
    else Reflect.deleteProperty(globalThis, 'location')
  }
}

const {composerFileResults, projectAttachment, resolveSelection, api} = await loadLibrary()

test('library selections resolve metadata once and preserve order without loading documents', async () => {
  const resolve = spyOn(api, 'resolveComposerReferences').mockResolvedValue({
    skills: [{entryId: 's', path: '/mnt/skill-packs/pack/task/SKILL.md', name: '任务'}],
    wiki: [{spaceId: 'wiki', pageId: '', title: '资料'}, {spaceId: 'wiki', pageId: 'a', title: '目录', description: '索引'}],
  })
  const signal = new AbortController().signal
  const file = {kind: 'file', id: 'f', name: '报告.pdf', path: '/报告.pdf'} as LibraryNode
  const page = {kind: 'page', id: 'p', spaceId: 'wiki', pageId: 'a'} as LibraryNode
  try {
    expect((await resolveSelection([file], signal)).parts).toEqual([])
    expect(resolve).not.toHaveBeenCalled()
    const {parts, attachments} = await resolveSelection([page, file, {kind: 'skill', id: 's'},
      {kind: 'space', id: 'w', spaceId: 'wiki'}, page] as LibraryNode[], signal)
    expect(resolve).toHaveBeenCalledTimes(1)
    expect(resolve).toHaveBeenCalledWith({entryIds: ['p', 's', 'w']}, {signal})
    expect(attachments.map(item => item.name)).toEqual(['报告.pdf'])
    expect(parts.map(part => part.case)).toEqual(['wiki', 'skill', 'wiki', 'wiki'])
    expect(parts[0].value).toMatchObject({title: '目录', description: '索引'})
    expect(parts[2].value).toMatchObject({title: '资料'})
    await expect(resolveSelection([{kind: 'skill', name: '已删除', id: 'missing'}] as LibraryNode[], signal))
      .rejects.toThrow('无法引用「已删除」')
  } finally {
    resolve.mockRestore()
  }
})

test('file search keeps shared files and attachable folders without duplicating other menu sections', () => {
  const nodes = [
    {id: '1', name: '报告.pdf', kind: 'document', role: 'viewer', ownerName: '小李', relativePath: '共享/报告.pdf'},
    {id: '2', name: '图集', kind: 'folder', role: 'owner', path: '/设计/图集'},
    {kind: 'page'}, {kind: 'skill'}, {kind: 'space'}, {kind: 'skill_pack'}, {kind: 'sticker_pack'},
    {kind: 'folder', scope: 'knowledge'}, {kind: 'image', hidden: true},
  ] as LibraryNode[]
  expect(composerFileResults(nodes)).toEqual([
    {title: '报告.pdf', kind: 'document', description: '文档 · 小李 · 共享',
      attachment: {path: '/mnt/files/1/报告.pdf', name: '报告.pdf', directory: undefined}},
    {title: '图集', kind: 'folder', description: '文件夹 · /设计',
      attachment: {path: '/mnt/files/2/图集', name: '图集', directory: true}},
  ])
})

test('project files use workspace paths and project folders use their library entry ID', () => {
  expect(projectAttachment({entryId: '3', path: '/项目/说明.md', directory: false}))
    .toEqual({path: '/项目/说明.md', name: '说明.md'})
  expect(projectAttachment({entryId: '4', path: '/项目/素材', directory: true}))
    .toEqual({path: '/mnt/files/4/素材', name: '素材', directory: true})
})
