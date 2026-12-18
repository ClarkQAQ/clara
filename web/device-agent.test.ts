import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, expect, spyOn, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { DesktopDeviceSchema, ListDevicesResponseSchema } from './src/rpc/cloud/v1/workspace_pb'

const origin = 'https://clara.test'
const globals = {location: {origin}, sessionStorage: {getItem: () => 'browser-token'}}
const originals = Object.keys(globals).map(name => [name, Object.getOwnPropertyDescriptor(globalThis, name)] as const)

beforeEach(() => {
  for (const [name, value] of Object.entries(globals)) Object.defineProperty(globalThis, name, {configurable: true, value})
})

afterEach(() => {
  for (const [name, descriptor] of originals) {
    if (descriptor) Object.defineProperty(globalThis, name, descriptor)
    else Reflect.deleteProperty(globalThis, name)
  }
})

test('the browser authorizes a desktop installation with the callback and PKCE challenge', async () => {
  const fetch = spyOn(globalThis, 'fetch')
  try {
    const {authorizeDesktop} = await import('./src/desktop-api')
    const redirect = 'http://127.0.0.1:42301/oauth/callback'
    const challenge = 'x'.repeat(43)
    fetch.mockResolvedValueOnce(Response.json({code: 'grant'}))

    expect(await authorizeDesktop(redirect, challenge)).toEqual({code: 'grant'})
    expect(fetch).toHaveBeenCalledTimes(1)
    const [url, options] = fetch.mock.calls[0]
    expect(String(url)).toBe(origin + '/api/desktop/authorize')
    expect(options?.method).toBe('POST')
    expect(new Headers(options?.headers).get('Authorization')).toBe('Bearer browser-token')
    expect(JSON.parse(String(options?.body))).toEqual({redirect_uri: redirect, code_challenge: challenge})
  } finally {
    fetch.mockRestore()
  }
})

test('local device availability and Agent access are independent of SSH and of each other', async () => {
  const {DesktopDeviceRow} = await import('./src/connections')
  const render = (online: boolean, enabled: boolean, blocked = false) => renderToStaticMarkup(createElement(DesktopDeviceRow, {
    device: create(DesktopDeviceSchema, {id: 'lab', name: '实验室', platform: 'macos', online, enabled, lastSeenAt: 1700000000000n}),
    blocked, toggle() {}, open() {},
  }))
  const paused = render(true, false)
  expect(paused).toContain('macOS')
  expect(paused).toContain('>在线<')
  expect(paused).toContain('id="desktop-lab"')
  expect(paused).toContain('aria-label="重命名 实验室"')
  expect(paused).not.toContain('disabled=""')
  expect(paused).toContain('aria-label="启用 实验室"')
  expect(paused).not.toContain('checked=""')
  expect(paused).not.toContain('密钥')
  const offline = render(false, true)
  expect(offline).toContain('>离线<')
  expect(offline).toContain('上次在线')
  expect(offline).toContain('aria-label="重命名 实验室"')
  expect(offline).toContain('checked=""')
  expect(offline).toContain('撤销授权')
  expect(offline).not.toContain('disabled=""')
  expect(render(true, true, true).match(/disabled=""/g)).toHaveLength(3)
})

test('the home composer sits directly below the greeting without a workspace selector', async () => {
  const {ChatHome} = await import('./src/chat-home')
  const html = renderToStaticMarkup(createElement(ChatHome, {name: 'Clara', children: createElement('form')}))
  expect(html).toContain('<div class="home-compose"><form></form></div>')
  expect(html).not.toContain('选择项目')
  expect(html).not.toContain('工作环境')
})

test('personal Agent details hide SSH when disabled without hiding local devices', async () => {
  const {AgentConnectionList} = await import('./src/connections')
  const snapshot = create(ListDevicesResponseSchema, {
    desktopDevices: [{id: 'local', name: '办公电脑', enabled: true, online: true}],
    devices: [{alias: 'remote-linux', keyId: 'key', enabled: true}],
  })
  const render = (sshEnabled: boolean) => renderToStaticMarkup(createElement(AgentConnectionList, {snapshot: {...snapshot, sshEnabled}}))
  expect(render(false)).toContain('办公电脑')
  expect(render(false)).not.toContain('SSH')
  expect(render(false)).not.toContain('remote-linux')
  expect(render(true)).toContain('SSH 连接')
  expect(render(true)).toContain('remote-linux')
})

test('managing another account scopes every connection operation and revokes only a desktop session', async () => {
  const {connectionClient} = await import('./src/connections')
  const requests: [string, unknown][] = []
  const fetch = spyOn(globalThis, 'fetch').mockImplementation(async (url, options) => {
    const body = await new Response(options?.body).json()
    requests.push([String(url).split('/').pop()!, body])
    return Response.json({})
  })
  try {
    const accountId = 'managed-account'
    const client = connectionClient(accountId)
    await client.listDevices({})
    await client.putDevice({device: {alias: 'lab'}, createOnly: true})
    await client.setDeviceEnabled({alias: 'lab', enabled: true})
    await client.probeDevice({alias: 'lab'})
    await client.deleteDevice({alias: 'lab'})
    await client.createSSHKey({name: 'key'})
    await client.deleteSSHKey({id: 'key-id'})
    await client.renameDesktopDevice({id: 'desktop-id', name: '实验室'})
    await client.setDesktopDeviceEnabled({id: 'desktop-id', enabled: true})
    await client.revokeSession({id: 'session-id'})
    const own = connectionClient()
    await own.listDevices({})
    await own.renameDesktopDevice({id: 'my-desktop', name: '工作电脑'})
    await own.revokeSession({id: 'my-session'})
    expect(requests).toEqual([
      ['AdminListDevices', {accountId}],
      ['AdminPutDevice', {accountId, device: {alias: 'lab'}, createOnly: true}],
      ['AdminSetDeviceEnabled', {accountId, alias: 'lab', enabled: true}],
      ['AdminProbeDevice', {accountId, alias: 'lab'}],
      ['AdminDeleteDevice', {accountId, alias: 'lab'}],
      ['AdminCreateSSHKey', {accountId, name: 'key'}],
      ['AdminDeleteSSHKey', {accountId, id: 'key-id'}],
      ['AdminRenameDesktopDevice', {accountId, id: 'desktop-id', name: '实验室'}],
      ['AdminSetDesktopDeviceEnabled', {accountId, id: 'desktop-id', enabled: true}],
      ['AdminRevokeDesktopDevice', {accountId, sessionId: 'session-id'}],
      ['ListDevices', {}],
      ['RenameDesktopDevice', {id: 'my-desktop', name: '工作电脑'}],
      ['RevokeSession', {id: 'my-session'}],
    ])
  } finally {
    fetch.mockRestore()
  }
})
