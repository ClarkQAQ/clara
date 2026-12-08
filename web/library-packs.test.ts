import { expect, spyOn, test } from 'bun:test'

test('pack rename accepts 204 and returns the updated descriptor', async () => {
  const mock = await mockLibrary()
  try {
    const pack = {entryId:'42', kind:'sticker_pack', name:'原名称', role:'owner'} as const
    mock.fetch.mockResolvedValueOnce(new Response(null, {status:204}))
    expect(await mock.api.savePack(pack.kind, '新名称', pack)).toEqual({...pack, name:'新名称'})
    const [url, request] = mock.fetch.mock.calls[0]
    expect(String(url)).toBe('https://clara.test/api/library/packs/42')
    expect(request?.method).toBe('PATCH')
    expect(JSON.parse(String(request?.body))).toEqual({name:'新名称'})
  } finally { mock.restore() }
})

test('pack ZIP conflict retries its original staged upload', async () => {
  const mock = await mockLibrary()
  try {
    const file = new File(['zip'], 'stickers.zip')
    mock.fetch
      .mockResolvedValueOnce(Response.json({mode:'presigned', url:'https://storage.test/upload', method:'PUT', headers:{}, uploadId:'staged-zip', expiresAt:Date.now() + 60_000}))
      .mockResolvedValueOnce(new Response(null, {status:204}))
      .mockResolvedValueOnce(Response.json({revision:'revision-one', conflicts:['cat.webp']}, {status:409}))
      .mockResolvedValueOnce(new Response(null, {status:204}))
    expect(await mock.api.uploadLibraryZip(file, undefined, 'pack-7')).toEqual({revision:'revision-one', conflicts:['cat.webp']})
    expect(await mock.api.uploadLibraryZip(file, 'revision-one', 'pack-7')).toBeUndefined()
    const [initial, , , resumed] = mock.fetch.mock.calls
    expect(JSON.parse(String(initial[1]?.body)).target).toEqual({kind:'pack_zip', name:'stickers.zip', entryId:'pack-7'})
    expect(String(resumed[0])).toBe('https://clara.test/api/transfers/uploads/staged-zip/complete')
    expect(JSON.parse(String(resumed[1]?.body))).toEqual({revision:'revision-one'})
  } finally { mock.restore() }
})

async function mockLibrary() {
  const globals = {location:{origin:'https://clara.test'}, sessionStorage:{getItem:() => ''}, localStorage:{getItem:() => ''}}
  const descriptors = Object.fromEntries(Object.keys(globals).map(key => [key, Object.getOwnPropertyDescriptor(globalThis, key)]))
  for (const [key, value] of Object.entries(globals)) Object.defineProperty(globalThis, key, {value, configurable:true})
  const fetch = spyOn(globalThis, 'fetch')
  function restore() {
    fetch.mockRestore()
    for (const [key, descriptor] of Object.entries(descriptors)) {
      if (descriptor) Object.defineProperty(globalThis, key, descriptor)
      else Reflect.deleteProperty(globalThis, key)
    }
  }
  try {
    return {api:await import('./src/library-api'), fetch, restore}
  } catch (reason) {
    restore()
    throw reason
  }
}
