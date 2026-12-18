import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { buildAgentTurnGroups, messageDisplayText } from './src/agent-turn-groups'
import { ChatMessageSchema, EventSchema } from './src/rpc/cloud/v1/conversations_pb'

test('steering batches retain their files without becoming navigation targets', () => {
  const prompt = create(ChatMessageSchema, {id:'prompt', sendKey:'prompt', role:'clara', turnId:'t', text:'Start'})
  const steer = create(ChatMessageSchema, {id:'guide', sendKey:'guide', role:'user', turnId:'t', text:'Check this'})
  const file = create(ChatMessageSchema, {id:'file', sendKey:'guide', role:'user', turnId:'t',
    attachment:{name:'notes.txt', path:'/files/notes.txt'}})
  const answer = create(ChatMessageSchema, {id:'reply', sendKey:'reply', role:'assistant', turnId:'t', text:'Done'})
  const events = [create(EventSchema, {turnId:'t', kind:'steer', text:'guide'})]
  const groups = buildAgentTurnGroups([prompt, steer, file, answer], 0n, new Map(), events)
  expect(groups.steering.get('t')?.get('guide')).toEqual([steer, file])
  expect(groups.byMessage.get('file')).toBe('t')
  expect(groups.entries).toEqual([{id:'t', targetMessageId:'prompt', inputMessageId:'prompt', prompt:'Start', reply:'Done'}])

  const page = buildAgentTurnGroups([file, answer], 0n, new Map(), events)
  expect(page.steering.get('t')?.get('guide')).toEqual([file])
  expect(page.entries[0].targetMessageId).toBe('reply')
})

test('a late steer requeued as the next turn prompt stays outside the original fold', () => {
  const prompt = create(ChatMessageSchema, {id:'guide', sendKey:'guide', role:'user', turnId:'next', text:'Next'})
  const events = [create(EventSchema, {turnId:'previous', kind:'steer', text:'guide'})]
  const groups = buildAgentTurnGroups([prompt], 0n, new Map(), events)
  expect(groups.steering.get('previous')?.get('guide')).toEqual([])
  expect(groups.entries[0].targetMessageId).toBe('guide')
})

test('an independent attachment keeps its own message ID and joins its original turn', () => {
  const input = create(ChatMessageSchema, {id:'request', sendKey:'request', role:'user', turnId:'turn', sequence:1n, text:'Send it to me'})
  const file = create(ChatMessageSchema, {id:'file', sendKey:'file', role:'assistant', turnId:'turn', sequence:2n,
    attachment:{path:'/mnt/conversation/file/image.png', name:'image.png'}})
  const answer = create(ChatMessageSchema, {id:'answer', sendKey:'answer', role:'assistant', turnId:'turn', sequence:3n, text:'See the attachment'})
  const groups = buildAgentTurnGroups([input, file, answer], 0n, new Map())
  expect(groups.byMessage.get(file.id)).toBe('turn')
  expect(groups.entries[0]).toEqual({id:'turn', targetMessageId:'request', inputMessageId:'request', prompt:'Send it to me', reply:'See the attachment'})
  expect(messageDisplayText(file)).toBe('image.png')
})

test('attachment-only turns use filenames in navigation summaries', () => {
  const input = create(ChatMessageSchema, {id:'input-file', sendKey:'input-file', role:'user', turnId:'turn', sequence:1n,
    attachment:{path:'/mnt/conversation/input/file.txt', name:'input.txt'}})
  const output = create(ChatMessageSchema, {id:'output-file', sendKey:'output-file', role:'assistant', turnId:'turn', sequence:2n,
    attachment:{path:'/mnt/conversation/output/file.txt', name:'output.txt'}})
  const groups = buildAgentTurnGroups([input, output], 0n, new Map())
  expect(groups.entries[0]).toEqual({id:'turn', targetMessageId:'input-file', inputMessageId:'input-file', prompt:'input.txt', reply:'output.txt'})
})

test('attachment inputs with edited text use that text for quotes and turn navigation', () => {
  const input = create(ChatMessageSchema, {id:'input-file', sendKey:'input-file', role:'user', turnId:'turn', sequence:1n,
    text:'Summarize this file', attachment:{path:'/mnt/conversation/input/file.txt', name:'input.txt'}})
  expect(messageDisplayText(input)).toBe('Summarize this file')
  expect(buildAgentTurnGroups([input], 0n, new Map()).entries[0]?.prompt).toBe('Summarize this file')
})
