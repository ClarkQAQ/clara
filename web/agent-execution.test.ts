import { expect, test } from 'bun:test'
import { isActiveContextOperation, isActiveTurn } from './src/agent-execution'

test('停止中的轮次和上下文操作仍是活动项，直到进入终态', () => {
  const stopping = {state: 'stopping'}
  expect([{state: 'completed'}, stopping].find(isActiveTurn)).toBe(stopping)
  expect([{state: 'interrupted'}, stopping].findLast(isActiveContextOperation)).toBe(stopping)

  for (const state of ['completed', 'failed', 'stopped', 'interrupted']) {
    expect(isActiveTurn({state})).toBe(false)
    expect(isActiveContextOperation({state})).toBe(false)
  }
})
