import { expect, test } from 'bun:test'
import { loadRequestHistory, mergeRequestHistory } from './src/request-history'

const rows = (...ids: number[]) => ids.map(id => ({sequence: BigInt(id)}))
const page = (entries: number[], next: number, running: number[] = [], cursor = 0) => ({
  entries: rows(...entries), nextBefore: BigInt(next), running: rows(...running), cursor, stats: {count: cursor},
})

test('continuation keeps the live snapshot and discards overlapping history', () => {
  const current = page([9, 8], 8, [10], 7)
  const older = page([8, 6, 5], 5)
  expect(mergeRequestHistory(current, older, 'append')).toEqual(page([9, 8, 6, 5], 5, [10], 7))
})

test('refresh bridges multiple pages of new results without losing the loaded tail', async () => {
  const current = page([5, 4, 3, 2], 2)
  const calls: bigint[] = []
  const fresh = await loadRequestHistory(0n, current, async cursor => {
    calls.push(cursor)
    if (!cursor) return page([10, 9], 9, [11], 15)
    if (cursor === 9n) return page([8, 7], 7)
    return page([6, 5], 5)
  })
  expect(calls).toEqual([0n, 9n, 7n])
  expect(mergeRequestHistory(current, fresh, 'refresh')).toEqual(page([10, 9, 8, 7, 6, 5, 4, 3, 2], 2, [11], 15))
})

test('late completion inside the loaded range reappears in sequence order', async () => {
  const current = page([10, 9, 8, 6, 5], 5, [11, 7, 3])
  const fresh = await loadRequestHistory(0n, current, async cursor => {
    if (!cursor) return page([10, 9], 9, [11], 16)
    expect(cursor).toBe(9n)
    return page([8, 7], 7)
  })
  expect(mergeRequestHistory(current, fresh, 'refresh')).toEqual(page([10, 9, 8, 7, 6, 5], 5, [11], 16))
})
