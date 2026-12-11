import {expect, test} from 'bun:test'
import {create} from '@bufbuild/protobuf'
import {fileChatChoices, knowledgeChatChoices, knowledgeChatMeta} from './src/knowledge-chat-context'
import {ConversationSchema} from './src/rpc/cloud/v1/conversations_pb'

test('file chat choices use recency and exclude ineligible conversations from both groups', () => {
  const chats = [
    create(ConversationSchema, {id: 'old-pinned', updatedAt: 1n, pinned: true}),
    create(ConversationSchema, {id: 'related-b', updatedAt: 3n}),
    create(ConversationSchema, {id: 'agent', updatedAt: 8n, clara: true}),
    create(ConversationSchema, {id: 'related-a', updatedAt: 3n}),
    create(ConversationSchema, {id: 'archived', updatedAt: 7n, archived: true}),
    create(ConversationSchema, {id: 'temporary', updatedAt: 6n, temporary: true}),
    create(ConversationSchema, {id: 'unrelated', updatedAt: 5n}),
  ]
  const refs = ['agent', 'related-b', 'old-pinned', 'related-a', 'archived', 'removed'].map(id => ({id}))
  const {related, recent} = fileChatChoices(chats, refs)
  expect(related.map(chat => chat.id)).toEqual(['related-a', 'related-b', 'old-pinned'])
  expect(recent.map(chat => chat.id)).toEqual(['unrelated'])
  expect(fileChatChoices(chats).related).toEqual([])
})

test('Wiki chat choices stay scoped to the space across pages', () => {
  const meta = (spaceId: string, pageId: string) => knowledgeChatMeta({spaceId, pageId})
  const chats = [
    create(ConversationSchema, {id: 'first-page', updatedAt: 1n, meta: meta('space', 'first')}),
    create(ConversationSchema, {id: 'second-page', updatedAt: 2n, meta: meta('space', 'second')}),
    create(ConversationSchema, {id: 'other-space', updatedAt: 3n, meta: meta('other', 'third')}),
  ]
  const {related, recent} = knowledgeChatChoices(chats, 'space')
  expect(related.map(chat => chat.id)).toEqual(['second-page', 'first-page'])
  expect(recent.map(chat => chat.id)).toEqual(['other-space'])
  expect(knowledgeChatChoices(chats, '')).toEqual({related: [], recent: []})
})
