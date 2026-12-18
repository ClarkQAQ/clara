import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { composerContent, inlineText, queueParts, readParts, referenceError, skillPart, type InlinePart } from './src/composer-content'
import { ComposerContentSchema, QueuedMessageSchema } from './src/rpc/cloud/v1/conversations_pb'

test('mixed references preserve order and identities without model instructions in plain text', () => {
  const first = skillPart({name: 'Go', entryId: 'a', path: '/one/SKILL.md', description: '开发', packName: '官方'})
  const second = skillPart({name: 'Go', entryId: 'b', path: '/two/SKILL.md', description: '调试', packName: '个人'})
  const parts: InlinePart[] = [
    {case: 'text', value: '请用'}, first, second, {case: 'text', value: '\n'},
    {case: 'wiki', value: {spaceId: 'wiki', pageId: 'page', title: '说明', description: '简介', spaceName: '文档'}},
    first, {case: 'text', value: '。'},
  ]
  const content = create(ComposerContentSchema, composerContent(parts))
  expect(readParts(content)).toEqual(parts)
  const item = create(QueuedMessageSchema, {composerContent: content, text: 'private instructions'})
  expect(queueParts(item)).toEqual(parts)
  expect(inlineText(queueParts(item))).toBe('请用GoGo\n说明Go。')
})

test('legacy wiki references keep a nonempty label when resubmitted alone', () => {
  const item = create(QueuedMessageSchema, {knowledgeReferences: [{spaceId: 'wiki', pageId: 'page'}]})
  const restored = create(ComposerContentSchema, composerContent(queueParts(item)))
  expect(restored.parts[0].value.value).toMatchObject({title: 'Wiki 页面'})
})

test('message and queue round trips keep repeated chat references with the same title distinct', () => {
  const chat = (conversationId: string): InlinePart => ({case: 'chat', value: {conversationId, title: '周报'}})
  const parts: InlinePart[] = [
    {case: 'text', value: '对比'}, chat('first'), {case: 'text', value: '与'}, chat('second'), chat('first'),
  ]
  const content = create(ComposerContentSchema, composerContent(parts))
  expect(readParts(content)).toEqual(parts)
  const item = create(QueuedMessageSchema, {composerContent: content, text: 'internal context'})
  expect(queueParts(item)).toEqual(parts)
  expect(inlineText(queueParts(item))).toBe('对比周报与周报周报')
})

test('only distinct references count towards per-message limits', () => {
  const parts = Array.from({length: 10}, (_, i): InlinePart => ({case: 'wiki', value: {spaceId: 'one', pageId: String(i), title: '同名'}}))
  expect(referenceError([...parts, ...parts])).toBeUndefined()
  expect(referenceError([...parts, {case: 'wiki', value: {spaceId: 'two', pageId: '0', title: '同名'}}])).toBeDefined()
})

test('messages and queued drafts preserve same-name devices and repeated references', () => {
  const ssh: InlinePart = {case: 'device', value: {kind: 'ssh', id: 'dev', name: 'dev'}}
  const desktop: InlinePart = {case: 'device', value: {kind: 'desktop', id: 'installation-42', name: 'dev'}}
  const parts: InlinePart[] = [ssh, {case: 'text', value: ' 和 '}, desktop, ssh]
  const content = create(ComposerContentSchema, composerContent(parts))
  expect(readParts(content)).toEqual(parts)
  const item = create(QueuedMessageSchema, {composerContent: content})
  expect(queueParts(item)).toEqual(parts)
  expect(inlineText(queueParts(item))).toBe('dev 和 devdev')
})
