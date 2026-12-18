import { expect, test } from 'bun:test'
import { renderToStaticMarkup } from 'react-dom/server'

async function loadReferences() {
  const location = Object.getOwnPropertyDescriptor(globalThis, 'location')
  try {
    Object.defineProperty(globalThis, 'location', {configurable: true, value: {origin: 'https://clara.test'}})
    return await import('./src/inline-reference')
  } finally {
    if (location) Object.defineProperty(globalThis, 'location', location)
    else Reflect.deleteProperty(globalThis, 'location')
  }
}

const {conversationHash, InlineContent, InlineNavigation} = await loadReferences()

test('inline chat links use the workspace route and respect editor navigation', () => {
  const content = <InlineContent parts={[
    {case: 'text', value: '参考'},
    {case: 'chat', value: {conversationId: 'a&b/c', title: '周报'}},
  ]} />
  const message = renderToStaticMarkup(content)
  expect(conversationHash('')).toBe('')
  expect(message).toContain('参考<a')
  expect(message).toContain('data-kind="chat"')
  expect(message).toContain('href="/#chat=a%26b%2Fc"')
  expect(message).toContain('周报</a>')
  expect(message).not.toContain('target=')
  const editor = renderToStaticMarkup(<InlineNavigation value={{newTab: true}}>{content}</InlineNavigation>)
  expect(editor).toContain('target="_blank"')
  expect(editor).toContain('rel="noopener"')
})

test('same-name devices link to distinct settings targets with their snapshot names', () => {
  const content = <InlineContent parts={[
    {case: 'device', value: {kind: 'ssh', id: 'dev', name: 'dev'}},
    {case: 'text', value: ' 与 '},
    {case: 'device', value: {kind: 'desktop', id: 'desktop-01', name: 'dev'}},
  ]} />
  const message = renderToStaticMarkup(content)
  expect(message).toContain('href="/settings/devices?ssh=dev"')
  expect(message).toContain('href="/settings/devices?desktop=desktop-01"')
  expect(message).toContain('aria-description="SSH 连接"')
  expect(message).toContain('aria-description="本地设备"')
  expect(message).toContain('dev</a> 与 <a')
  expect(message).not.toContain('target=')
  const editor = renderToStaticMarkup(<InlineNavigation value={{newTab: true}}>{content}</InlineNavigation>)
  expect(editor.match(/target="_blank"/g)).toHaveLength(2)
})
