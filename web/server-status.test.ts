import { expect, test } from 'bun:test'
import { probeServer } from './src/server-status'

test('server probe uses an uncached same-origin request without credentials', async () => {
  const {signal} = new AbortController()
  const request = async (path: RequestInfo | URL, options?: RequestInit) => {
    expect(path).toBe('/api/health')
    expect(options).toEqual({cache:'no-store', credentials:'omit', redirect:'error', signal})
    return new Response(null, {status:204, headers:{'X-Clara-Status':'ok'}})
  }
  expect(await probeServer(signal, request)).toBe(true)
})

test('desktop server probe sends the native session cookie', async () => {
  const {signal} = new AbortController()
  const request = async (_path: RequestInfo | URL, options?: RequestInit) => {
    expect(options?.credentials).toBe('same-origin')
    return new Response(null, {status:204, headers:{'X-Clara-Status':'ok'}})
  }
  expect(await probeServer(signal, request, 'same-origin')).toBe(true)
})

test('server probe rejects a proxy response, an unmarked success, and an unavailable server', async () => {
  const {signal} = new AbortController()
  const unrelated = [
    new Response('<!doctype html>', {headers:{'Content-Type':'text/html'}}),
    new Response(null, {status:204}),
    new Response(null, {status:503, headers:{'X-Clara-Status':'ok'}}),
  ]
  for (const response of unrelated) {
    expect(await probeServer(signal, async () => response)).toBe(false)
  }
})
