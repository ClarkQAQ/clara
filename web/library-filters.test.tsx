import { expect, test } from 'bun:test'
import { renderToStaticMarkup } from 'react-dom/server'
import { categories, libraryEntriesQuery, useLibraryPreferences } from './src/library-filters'
import type { LibraryNode } from './src/library-nodes'

function preferences(accountId: string) {
  let current!: ReturnType<typeof useLibraryPreferences>
  function Browser() {
    current = useLibraryPreferences(accountId)
    return null
  }
  renderToStaticMarkup(<Browser />)
  return current
}

test('library categories and sort are stored separately per account and ignore obsolete values', () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  const values = new Map([['clara:library-category:a', 'recommended'], ['clara:library-sort:a', 'unknown']])
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, value),
  } })
  try {
    expect(categories.map(([id]) => id)).toEqual(['all', 'spaces', 'skills', 'stickers', 'memory', 'media', 'documents'])
    const first = preferences('a')
    expect(first).toMatchObject({ category: 'all', sort: 'modified' })
    first.setCategory('media')
    first.setSort('natural')
    expect(preferences('a')).toMatchObject({ category: 'media', sort: 'natural' })
    expect(preferences('b')).toMatchObject({ category: 'all', sort: 'modified' })
    Object.defineProperty(globalThis, 'localStorage', { configurable: true, get() { throw new Error('unavailable') } })
    expect(preferences('a')).toMatchObject({ category: 'all', sort: 'modified' })
    expect(() => preferences('a').setSort('natural')).not.toThrow()
  } finally {
    if (previous) Object.defineProperty(globalThis, 'localStorage', previous)
    else Reflect.deleteProperty(globalThis, 'localStorage')
  }
})

const defaults = { category: 'all', sort: 'modified', favorites: false, q: '', owner: '', source: '' } as const
function query(options: Partial<Parameters<typeof libraryEntriesQuery>[0]>) {
  return Object.fromEntries(libraryEntriesQuery({ ...defaults, ...options }))
}

test('folder queries keep search, filters and sort scoped to their parent', () => {
  expect(query({})).toEqual({ parentId: 'root', category: 'all', sort: 'modified' })
  const parent = { id: 'folder', scope: '' }
  expect(query({ parent, category: 'documents', q: ' report ', owner: 'shared', source: 'uploaded', sort: 'natural' }))
    .toEqual({ parentId: parent.id, category: 'documents', q: 'report', owner: 'shared', source: 'uploaded', sort: 'natural' })
  expect(query({ category: 'documents', favorites: true, sort: 'natural' }))
    .toEqual({ parentId: 'root', view: 'favorites', sort: 'natural' })
})

test('pack queries keep members and nested folders visible for all and the matching category', () => {
  for (const [id, scope, category] of [
    ['skills', 'skill_pack', 'skills'], ['faces', 'sticker_pack', 'stickers'], ['subfolder', 'sticker_pack', 'stickers'],
  ] as const) {
    const parent = { id, scope }
    expect(query({ parent })).toEqual({ parentId: id, sort: 'modified' })
    expect(query({ parent, category, q: 'wave' })).toEqual({ parentId: id, sort: 'modified', q: 'wave' })
    expect(query({ parent, category: 'memory' })).toEqual({ parentId: id, sort: 'modified', category: 'memory' })
  }
})

test('sharing is available on a sticker pack but hidden for its members', async () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'location')
  Object.defineProperty(globalThis, 'location', { configurable: true, value: { origin: 'https://clara.test' } })
  try {
    const { libraryShareLabel } = await import('./src/library-share')
    const pack = { id: 'pack', shareTargetId: 'pack', packId: 'pack', scope: 'sticker_pack', kind: 'sticker_pack' } as LibraryNode
    expect(libraryShareLabel(pack)).toBe('分享')
    expect(libraryShareLabel({ ...pack, id: 'sticker', kind: 'sticker' })).toBeUndefined()
    expect(libraryShareLabel({ ...pack, id: 'folder', kind: 'folder' })).toBeUndefined()
  } finally {
    if (previous) Object.defineProperty(globalThis, 'location', previous)
    else Reflect.deleteProperty(globalThis, 'location')
  }
})
