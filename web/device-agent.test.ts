import { expect, spyOn, test } from 'bun:test'

test('the browser authorizes a device and addresses its reverse Agent through Cloud', async () => {
  const origin = 'https://clara.test'
  const globals = {location: {origin}, sessionStorage: {getItem: () => 'browser-token'}}
  const originals = Object.keys(globals).map(name => [name, Object.getOwnPropertyDescriptor(globalThis, name)] as const)
  const fetch = spyOn(globalThis, 'fetch')
  try {
    for (const [name, value] of Object.entries(globals)) Object.defineProperty(globalThis, name, {configurable: true, value})
    const {authorizeDesktop, desktopDevices, desktopCall} = await import('./src/desktop-api')
    const redirect = 'http://127.0.0.1:42301/oauth/callback'
    const challenge = 'x'.repeat(43)
    const device = {id: 'lab', name: 'Lab', online: true}
    const workspaces = [{id: 'project', name: 'Project'}]
    fetch.mockResolvedValueOnce(Response.json({code: 'grant'}))
      .mockResolvedValueOnce(Response.json({devices: [device]}))
      .mockResolvedValueOnce(Response.json({workspaces}))

    expect(await authorizeDesktop(redirect, challenge)).toEqual({code: 'grant'})
    expect(await desktopDevices()).toEqual([device])
    expect(await desktopCall(device.id, 'workspaces', {}, undefined, 'request')).toEqual({workspaces})
    expect(fetch.mock.calls.map(([url, options]) => {
      expect(options?.method).toBe('POST')
      expect(new Headers(options?.headers).get('Authorization')).toBe('Bearer browser-token')
      return [String(url), JSON.parse(String(options?.body))]
    })).toEqual([
      [origin + '/api/desktop/authorize', {redirect_uri: redirect, code_challenge: challenge}],
      [origin + '/api/desktop/devices', {}],
      [origin + '/api/desktop/call', {device_id: device.id, request_id: 'request', method: 'workspaces', params: {}}],
    ])
  } finally {
    fetch.mockRestore()
    for (const [name, descriptor] of originals) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor)
      else Reflect.deleteProperty(globalThis, name)
    }
  }
})
