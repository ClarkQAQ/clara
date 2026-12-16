import { expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { createPagedList, ListContinuation, ListStatus, mergeListRows } from './src/paged-list'

type Page = {rows: number[]; next: bigint}

function fixture() {
  const requests: {cursor: bigint; signal: AbortSignal; current?: Page; resolve: (page: Page) => void; reject: () => void}[] = []
  let key = 'one'
  let state: {data?: Page; cursor?: bigint; busy: boolean; error: string; moreError: string; loadingMore: boolean}
  const list = createPagedList<Page, bigint>(() => ({
    key, first: 0n,
    load(cursor, signal, current) {
      const {promise, resolve, reject} = Promise.withResolvers<Page>()
      requests.push({cursor, signal, current, resolve, reject})
      return promise
    },
    next: page => page.next,
    merge: (current, page, mode) => ({next: mode === 'append' ? page.next : current.next, rows: mergeListRows(current.rows, page.rows, mode, id => BigInt(id))}),
  }), value => {state = value})
  async function start() {
    const request = list.refresh()
    requests[0].resolve({rows: [4, 3], next: 3n})
    await request
  }
  return {...list, requests, start, get state() { return state }, changeKey() {key = 'two'}}
}

test('quiet refresh and append use the latest loaded range in either order', async () => {
  for (const headFirst of [true, false]) {
    const list = fixture()
    await list.start()
    const first = headFirst ? list.refresh(true) : list.more()
    const second = headFirst ? list.more() : list.refresh(true)
    await list.more()
    expect(list.requests).toHaveLength(2)
    expect(list.state.loadingMore).toBe(true)
    const head = {rows: [5, 4], next: 4n}
    const tail = {rows: [3, 2], next: 2n}
    list.requests[1].resolve(headFirst ? head : tail)
    await first
    const refresh = list.requests[headFirst ? 1 : 2]
    expect(refresh.current?.rows).toEqual(headFirst ? [4, 3] : [4, 3, 2])
    const append = list.requests[headFirst ? 2 : 1]
    expect(append.current).toBeUndefined()
    expect(append.cursor).toBe(3n)
    list.requests[2].resolve(headFirst ? tail : head)
    await second
    expect(list.state.data?.rows).toEqual([5, 4, 3, 2])
    expect(list.state.cursor).toBe(2n)
    expect(list.state.loadingMore).toBe(false)
  }
})

test('a burst of refreshes schedules one follow-up without aborting the active request', async () => {
  const list = fixture()
  await list.start()
  const first = list.refresh(true)
  const second = list.refresh(true)
  expect(list.refresh(true)).toBe(second)
  expect(list.requests).toHaveLength(2)
  expect(list.requests[1].signal.aborted).toBe(false)
  list.requests[1].resolve({rows: [5, 4], next: 4n})
  await first
  expect(list.requests).toHaveLength(3)
  expect(list.requests[2].current?.rows).toEqual([5, 4, 3])
  list.requests[2].resolve({rows: [6, 5], next: 5n})
  await second
  expect(list.state.data?.rows).toEqual([6, 5, 4, 3])
  expect(list.state.cursor).toBe(3n)
})

test('query changes abort the active load and discard stale responses and queued refreshes', async () => {
  const list = fixture()
  await list.start()
  const old = [list.more(), list.refresh(true), list.refresh(true)]
  list.changeKey()
  const latest = list.refresh()
  expect(list.state.data).toBeUndefined()
  expect(list.requests[1].signal.aborted).toBe(true)
  list.requests[1].resolve({rows: [1], next: 1n})
  list.requests[2].resolve({rows: [7], next: 0n})
  await Promise.all([...old, latest])
  await list.more()
  expect(list.state.data?.rows).toEqual([7])
  expect(list.requests).toHaveLength(3)
})

test('append errors preserve the list for retry and a repeated cursor stops loading', async () => {
  const list = fixture()
  await list.start()
  const failed = list.more()
  list.requests[1].reject()
  await failed
  expect(list.state.moreError).toBeTruthy()
  expect(list.state.error).toBe('')
  expect(list.state.data?.rows).toEqual([4, 3])
  const retry = list.more()
  expect(list.requests[2].cursor).toBe(3n)
  list.requests[2].resolve({rows: [2], next: 3n})
  await retry
  await list.more()
  expect(list.state.moreError).toBe('')
  expect(list.requests).toHaveLength(3)
})

test('string IDs refresh matching rows in place and preserve older rows', () => {
  const current = [{id: 'a', value: 0}, {id: 'b', value: 1}]
  const page = [{id: 'c', value: 2}, {id: 'a', value: 3}]
  expect(mergeListRows(current, page, 'refresh', row => row.id)).toEqual([...page, current[1]])
  expect(mergeListRows(current, page, 'append', row => row.id)).toEqual([...current, page[0]])
})

test('initial and continuation skeletons have distinct labels and only failed loads show a retry', () => {
  const initial = renderToStaticMarkup(createElement(ListStatus, {busy: true, error: '', columns: 6, refresh() {}}))
  expect(initial).toContain('aria-label="正在加载列表"')
  expect(initial.match(/<i>/g)).toHaveLength(30)
  const props = {hasMore: true, moreError: '', loadingMore: true, more() {}}
  expect(renderToStaticMarkup(createElement(ListContinuation, props))).toContain('aria-label="正在加载更多记录"')
  expect(renderToStaticMarkup(createElement(ListContinuation, {...props, loadingMore: false, moreError: '失败'}))).toContain('重试')
  expect(renderToStaticMarkup(createElement(ListContinuation, {...props, hasMore: false}))).toBe('')
})
