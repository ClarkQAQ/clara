import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { ConversationSchema, SearchHitSchema } from './src/rpc/cloud/v1/conversations_pb'

async function loadResults() {
  const location = Object.getOwnPropertyDescriptor(globalThis, 'location')
  try {
    Object.defineProperty(globalThis, 'location', {configurable: true, value: {origin: 'https://clara.test'}})
    return await import('./src/chat-results')
  } finally {
    if (location) Object.defineProperty(globalThis, 'location', location)
    else Reflect.deleteProperty(globalThis, 'location')
  }
}

const {matchChats, useChatResults} = await loadResults()

test('blank search shows only the six most recent ordinary chats', () => {
  const conversations = Array.from({length: 7}, (_, i) => create(ConversationSchema, {id: String(i), updatedAt: BigInt(i)}))
  conversations.push(
    create(ConversationSchema, {id: 'temp', updatedAt: 10n, temporary: true}),
    create(ConversationSchema, {id: 'archive', updatedAt: 9n, archived: true}),
    create(ConversationSchema, {id: 'clara', updatedAt: 8n, clara: true}),
  )
  expect(matchChats(conversations, '').map(item => item.conversationId)).toEqual(['6', '5', '4', '3', '2', '1'])
})

test('title and message matches merge by chat, preserve the first excerpt and exclude temporary chats', () => {
  const items = matchChats([
    create(ConversationSchema, {id: 'temp', title: 'go', temporary: true}),
    create(ConversationSchema, {id: 'prefix', title: 'Go guide', updatedAt: 3n}),
    create(ConversationSchema, {id: 'exact', title: 'GO', archived: true}),
    create(ConversationSchema, {id: 'contains', title: 'Using Go', updatedAt: 6n}),
  ], 'Go', [
    create(SearchHitSchema, {conversationId: 'temp', message: {text: 'Go'}}),
    create(SearchHitSchema, {conversationId: 'prefix', title: 'Old title', message: {text: 'Go\n   examples', createdAt: 2n}}),
    create(SearchHitSchema, {conversationId: 'prefix', message: {text: 'Other Go notes', createdAt: 1n}}),
    create(SearchHitSchema, {conversationId: 'remote', title: 'Files', message: {attachment: {name: 'demo.go'}}}),
  ])
  expect(items.map(item => item.conversationId)).toEqual(['exact', 'prefix', 'contains', 'remote'])
  expect(items[1]).toMatchObject({title: 'Go guide', subtitle: 'Go examples', date: 2n})
  expect(items[3]).toMatchObject({title: 'Files', subtitle: 'demo.go'})
})

test('local matches appear while searching and the query limit counts trimmed UTF-8 bytes', () => {
  const title = '界'.repeat(170) + 'ab'
  const conversations = [create(ConversationSchema, {id: 'local', title})]
  function render(query: string) {
    let results: ReturnType<typeof useChatResults> | undefined
    function Search() {
      results = useChatResults(conversations, query)
      return null
    }
    renderToStaticMarkup(createElement(Search))
    return results
  }
  expect(render('   ')).toMatchObject({items: [{conversationId: 'local'}], valid: true, busy: false})
  expect(render('  ' + title + ' ')).toMatchObject({items: [{title}], valid: true, busy: true, error: false})
  expect(render(title + 'a')).toMatchObject({items: [], valid: false, busy: false, error: false})
})
