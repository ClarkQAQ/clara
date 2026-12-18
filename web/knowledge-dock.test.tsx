import {afterEach, beforeEach, expect, test} from 'bun:test'
import {renderToStaticMarkup} from 'react-dom/server'
import {nearestDockAnchor, useKnowledgeDockBubble, useKnowledgeDockPosition} from './src/knowledge-dock-position'

const original = ['localStorage', 'window'].map(key => [key, Object.getOwnPropertyDescriptor(globalThis, key)] as const)
const stored = new Map<string, string>()
const viewport = {innerWidth: 1280}

beforeEach(() => {
  viewport.innerWidth = 1280
  stored.clear()
  Object.defineProperty(globalThis, 'window', {configurable: true, value: viewport})
  Object.defineProperty(globalThis, 'localStorage', {configurable: true, value: {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
  }})
})

afterEach(() => {
  for (const [key, descriptor] of original) {
    if (descriptor) Object.defineProperty(globalThis, key, descriptor)
    else Reflect.deleteProperty(globalThis, key)
  }
})

function loadDock(account = 'one', dock = true) {
  let result!: ReturnType<typeof useKnowledgeDockPosition> & {minimized: boolean}
  function Dock() {
    const bubble = useKnowledgeDockBubble(account, dock)
    result = {...useKnowledgeDockPosition(account, bubble), minimized: bubble.minimized}
    return null
  }
  renderToStaticMarkup(<Dock />)
  return result
}

test('workspace docks share one bubble preference per account and leave ordinary chats alone', () => {
  loadDock().setMinimized(true)
  expect(loadDock()).toMatchObject({minimized: true, anchor: 'bottom-right'})
  loadDock().selectPosition('bottom-left')
  expect([...stored.keys()]).toEqual(['clara.knowledge-dock.bubble.one'])
  expect(loadDock('one', false).minimized).toBe(false)
  expect(loadDock('two').minimized).toBe(false)
  loadDock('two').setMinimized(true)
  expect(loadDock('two').anchor).toBe('bottom-right')
  expect(loadDock()).toMatchObject({minimized: true, anchor: 'bottom-left'})
  loadDock().setMinimized(false)
  expect(loadDock()).toMatchObject({minimized: false, anchor: 'bottom-center'})
  expect(loadDock('two').minimized).toBe(true)
  loadDock().setMinimized(true)
  expect(loadDock().anchor).toBe('bottom-left')
})

test('a new bubble follows the panel side and remains movable on a narrow screen', () => {
  loadDock().selectPosition('bottom-left')
  loadDock().setMinimized(true)
  viewport.innerWidth = 390
  expect(loadDock().anchor).toBe('bottom-left')
  loadDock().selectPosition('bottom-right')
  expect(loadDock().anchor).toBe('bottom-right')
  loadDock().setMinimized(false)
  expect(loadDock().anchor).toBe('bottom-center')
  viewport.innerWidth = 1280
  expect(loadDock().anchor).toBe('bottom-left')
})

test('invalid or inaccessible preferences leave the panel available', () => {
  const key = 'clara.knowledge-dock.bubble.one'
  stored.set(key, '{"corner":"bottom-center","minimized":true}')
  expect(loadDock().minimized).toBe(false)
  stored.set(key, '{')
  expect(loadDock().minimized).toBe(false)
  Object.defineProperty(globalThis, 'localStorage', {configurable: true, get() { throw new Error('unavailable') }})
  expect(loadDock().minimized).toBe(false)
  expect(() => loadDock().setMinimized(true)).not.toThrow()
})

test('bubbles snap only to corners while the panel can also snap to the center', () => {
  const geometry = {left: 12, width: 368, dockWidth: 48}
  expect(nearestDockAnchor(geometry, 171, true)).toBe('bottom-left')
  expect(nearestDockAnchor(geometry, 172, true)).toBe('bottom-right')
  expect(nearestDockAnchor(geometry, 172, false)).toBe('bottom-center')
})
