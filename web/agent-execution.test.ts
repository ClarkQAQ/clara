import { expect, test } from 'bun:test'
import { isActiveContextOperation, isActiveTurn } from './src/agent-execution'

test('stopping turns and context operations remain active until they reach a terminal state', () => {
  const stopping = {state: 'stopping'}
  expect([{state: 'completed'}, stopping].find(isActiveTurn)).toBe(stopping)
  expect([{state: 'interrupted'}, stopping].findLast(isActiveContextOperation)).toBe(stopping)

  for (const state of ['completed', 'failed', 'stopped', 'interrupted']) {
    expect(isActiveTurn({state})).toBe(false)
    expect(isActiveContextOperation({state})).toBe(false)
  }
})
