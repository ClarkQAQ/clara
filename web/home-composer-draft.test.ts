import {afterEach, beforeEach, expect, test} from 'bun:test'
import {inlineText, legacyParts, textParts, type InlinePart} from './src/composer-content'
import {ComposerDraft, createComposerDrafts} from './src/home-composer-draft'

const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
const stored = new Map<string, string>()

beforeEach(() => {
  stored.clear()
  Object.defineProperty(globalThis, 'localStorage', {configurable: true, value: {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
    removeItem: (key: string) => stored.delete(key),
  }})
})

afterEach(() => {
  if (original) Object.defineProperty(globalThis, 'localStorage', original)
  else Reflect.deleteProperty(globalThis, 'localStorage')
})

test('accounts, conversations, workspaces and devices restore independent drafts', () => {
  function entries(account: string) {
    const drafts = createComposerDrafts(account)
    return [
      drafts.home(), drafts.conversation('agent'), drafts.conversation('a'), drafts.conversation('b'),
      drafts.home({fileId: 'a', path: '/a'}), drafts.home({fileId: 'b', path: '/b'}),
      drafts.home({spaceId: 'a', pageId: ''}), drafts.home({spaceId: 'a', pageId: 'b'}),
      drafts.home({spaceId: 'a', pageId: 'c'}), drafts.home({spaceId: 'b', pageId: 'c'}),
      drafts.device('a'), drafts.device('a', 'b'), drafts.device('b'), drafts.device('b', 'b'),
    ]
  }
  const drafts = entries('first')
  drafts.forEach((draft, index) => draft.edit({parts: textParts('  草稿\n' + index + '  ')}))
  expect(entries('first').map(draft => draft.getSnapshot())).toEqual(drafts.map(draft => draft.getSnapshot()))
  expect(entries('second').every(draft => draft.empty)).toBe(true)
  const file = createComposerDrafts('first').home({fileId: 'a', path: '/renamed'})
  expect(file.getSnapshot()).toEqual(drafts[4].getSnapshot())
})

test('only serializable composer fields survive reload, including a withdrawn question and its context', () => {
  const draft = createComposerDrafts('account').conversation('chat')
  const image = new File(['image'], 'example.png', {type: 'image/png'})
  const attachment = {path: '/mnt/files/example.png', name: image.name, mime: image.type, staged: true}
  const folder = {path: '/folder', name: 'folder', directory: true}
  const skill = {path: '/SKILL.md', name: 'skill'}
  const knowledge = [{spaceId: 'one', pageId: 'two', title: 'Example', spaceName: 'Wiki'}]
  const parts: InlinePart[] = [
    ...textParts('前'), {case: 'skill', value: skill}, {case: 'chat', value: {conversationId: 'another', title: '报告'}},
    {case: 'wiki', value: knowledge[0]}, ...textParts('后'),
  ]
  const knowledgeContext = {spaceId: 'current', pageId: ''}
  const quote = {id: 'withdrawn', preview: 'Question', question: true, revision: '9007199254740993'}
  draft.cloudCreation = {projectId: '', requestId: 'pending'}
  draft.plan = true
  draft.edit({attachments: [{...attachment, image}, folder], parts, knowledgeContext, quote})
  const restored = createComposerDrafts('account').conversation('chat')
  expect(restored.getSnapshot()).toEqual({attachments: [attachment, folder], parts, knowledgeContext, quote})
  expect(restored.cloudCreation).toBeUndefined()
  expect(restored.plan).toBeUndefined()
  restored.clearQuote(9007199254740993n)
  expect(restored.getSnapshot().quote).toEqual(quote)
  restored.clearQuote(9007199254740994n)
  expect(restored.getSnapshot().quote).toBeUndefined()
  expect(restored.getSnapshot().parts).toEqual(parts)
  restored.edit({attachments: [], parts: []})
  expect(restored.empty).toBe(true)
  expect(restored.getSnapshot().knowledgeContext).toBeUndefined()
  expect(stored.size).toBe(0)
})

test('reply-only drafts survive navigation and are removed when the quote is canceled', () => {
  const quote = {id: 'message', preview: 'original', revision: '0'}
  createComposerDrafts('account').conversation('chat').edit({quote})
  const draft = createComposerDrafts('account').conversation('chat')
  draft.clearQuote(0n)
  expect(draft.getSnapshot().quote).toEqual(quote)
  draft.clearQuote()
  expect(stored.size).toBe(0)
})

test('a delayed success cannot clear a newer edit even if the text is identical', () => {
  const drafts = createComposerDrafts('account')
  const draft = drafts.home()
  const updates: string[] = []
  const unsubscribe = draft.subscribe(() => updates.push(inlineText(draft.getSnapshot().parts)))
  draft.edit({parts: textParts('send')})
  const submitted = draft.getSnapshot()
  drafts.home().edit({parts: textParts('new')})
  drafts.home().edit({parts: textParts('send')})
  draft.clear(submitted)
  expect(inlineText(createComposerDrafts('account').home().getSnapshot().parts)).toBe('send')
  draft.clear(draft.getSnapshot())
  expect(stored.size).toBe(0)
  unsubscribe()
  draft.edit({parts: textParts('later')})
  expect(updates).toEqual(['send', 'new', 'send', ''])
})

test('temporary chats and device image bytes stay in memory', () => {
  new ComposerDraft().edit({parts: textParts('temporary')})
  const draft = createComposerDrafts('account').device('computer')
  draft.images.set('local', {data: 'bytes', mediaType: 'image/png'})
  draft.edit({attachments: [{name: 'device.png', path: 'local'}]})
  expect(stored.size).toBe(0)
  draft.edit({parts: textParts('keep')})
  const restored = createComposerDrafts('account').device('computer')
  expect(restored.getSnapshot().attachments).toEqual([])
  expect(inlineText(restored.getSnapshot().parts)).toBe('keep')
  expect(restored.images.size).toBe(0)
  draft.clear()
  expect(draft.images.size).toBe(0)
})

test('invalid records and storage failures do not prevent editing or switching drafts', () => {
  createComposerDrafts('account').home().edit({parts: textParts('test')})
  const [key] = stored.keys()
  stored.set(key, '{')
  expect(createComposerDrafts('account').home().empty).toBe(true)
  stored.set(key, '{"text":"keep","attachments":[null],"skills":null,"knowledge":[{}]}')
  expect(createComposerDrafts('account').home().getSnapshot()).toMatchObject({parts: textParts('keep'), attachments: []})
  stored.set(key, JSON.stringify({parts: [...textParts('keep'), {case: 'chat', value: {title: 'missing id'}}]}))
  expect(createComposerDrafts('account').home().getSnapshot().parts).toEqual(textParts('keep'))
  Object.defineProperty(globalThis, 'localStorage', {configurable: true, get() { throw new Error('unavailable') }})
  const drafts = createComposerDrafts('account')
  drafts.home().edit({parts: textParts('offline')})
  drafts.conversation('a').edit({parts: textParts('other')})
  expect(inlineText(drafts.home().getSnapshot().parts)).toBe('offline')
  drafts.home().clear()
  expect(drafts.home().empty).toBe(true)
})

test('a saved draft from the old attachment strip restores editable inline references', () => {
  const skills = [{name: '写作', path: '/writing/SKILL.md'}]
  const knowledge = [{spaceId: 'one', pageId: '', title: '资料空间'}]
  stored.set('legacy', JSON.stringify({text: '正文', skills, knowledge}))
  const draft = new ComposerDraft('legacy')
  expect(draft.getSnapshot().parts).toEqual(legacyParts('正文', skills, knowledge))
  expect(inlineText(draft.getSnapshot().parts)).toBe('写作资料空间正文')
  draft.edit({parts: draft.getSnapshot().parts.slice(1)})
  expect(inlineText(new ComposerDraft('legacy').getSnapshot().parts)).toBe('资料空间正文')
})
