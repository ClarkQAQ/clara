import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { promptGroups, promptLabel, promptTimeline } from './src/context-prompts'
import { ConversationContextMessageSchema, ConversationContextPromptSchema } from './src/rpc/cloud/v1/conversations_pb'

test('active sections share semantic groups while retaining their source and scope', () => {
  const mode = create(ConversationContextPromptSchema, {group: 'mode', kind: 'mode_workflow', scope: 'plan', source: 'prompt'})
  const cwd = create(ConversationContextPromptSchema, {group: 'environment', kind: 'environment', source: 'cwd'})
  const date = create(ConversationContextPromptSchema, {group: 'environment', kind: 'environment', source: 'current_date'})
  const groups = promptGroups([mode, cwd, date])
  expect([...groups.keys()]).toEqual(['协作模式', '运行环境'])
  expect(groups.get('运行环境')?.map(promptLabel)).toEqual(['工作目录', '当前日期'])
  expect(promptLabel(mode)).toBe('计划模式规则')
  expect(promptLabel(create(ConversationContextPromptSchema, {kind: 'knowledge_policy', source: 'clara-cloud'}))).toBe('知识使用规则')
})

test('the same injection journal follows the original indexes when earlier messages load', () => {
  const messages = [1n, 2n, 3n].map(index => create(ConversationContextMessageSchema, {index}))
  const [first, mode, memory, tail] = [1n, 3n, 3n, 4n].map((before, i) =>
    create(ConversationContextPromptSchema, {before, operation: ['add', 'replace', 'remove', 'replace'][i]}))
  const journal = [first, mode, memory, tail]
  const latest = promptTimeline(messages.slice(2), journal, 3n)
  expect(latest).toEqual([{before: 3n, changes: [mode, memory]}, {message: messages[2]}, {before: 4n, changes: [tail]}])
  expect(promptTimeline(messages, journal, 3n)).toEqual([
    {before: 1n, changes: [first]}, {message: messages[0]}, {message: messages[1]}, ...latest,
  ])
  expect(promptTimeline(messages, [], 3n)).toEqual(messages.map(message => ({message})))
  expect(promptTimeline([], [first], 0n)).toEqual([{before: 1n, changes: [first]}])
})
