import { useState } from 'react'
import type { LibraryNode } from '../library-nodes'

export const categories = [
  ['all', '全部'], ['spaces', '空间'], ['skills', '技能'], ['stickers', '贴纸'],
  ['memory', '记忆'], ['media', '媒体'], ['documents', '文档'],
] as const
export const sortOptions = [['modified', '最近修改'], ['natural', '自然排序']] as const

const categoryIDs = categories.map(([id]) => id)
const sortIDs = sortOptions.map(([id]) => id)
export type LibraryCategory = typeof categoryIDs[number]
type LibrarySort = typeof sortIDs[number]

function usePreference<T extends string>(key: string, options: readonly T[], initial?: T) {
  function read() {
    if (initial) return initial
    try {
      const stored = localStorage.getItem(key)
      return options.find(id => id === stored) ?? options[0]
    } catch {
      return options[0]
    }
  }
  const [saved, setSaved] = useState(() => ({ key, value: read() }))
  function select(value: T) {
    setSaved({ key, value })
    try {
      localStorage.setItem(key, value)
    } catch {
      // Keep the current choice when storage is unavailable.
    }
  }
  return [saved.key === key ? saved.value : read(), select] as const
}

export function useLibraryPreferences(accountId = '', initialCategory?: LibraryCategory) {
  const [category, setCategory] = usePreference('clara:library-category:' + accountId, categoryIDs, initialCategory)
  const [sort, setSort] = usePreference('clara:library-sort:' + accountId, sortIDs)
  const [layout, changeLayout] = usePreference('clara:library-layout:' + accountId, ['list', 'grid'])
  return { category, setCategory, sort, setSort, layout, changeLayout }
}

export function libraryEntriesQuery({ parent, category, sort, favorites, q, owner, source }: {
  parent?: Pick<LibraryNode, 'id' | 'scope'>
  category: LibraryCategory
  sort: LibrarySort
  favorites: boolean
  q: string
  owner: string
  source: string
}) {
  const query = new URLSearchParams({ parentId: parent?.id || 'root', sort })
  const packCategory = parent?.scope === 'skill_pack' ? 'skills' : parent?.scope === 'sticker_pack' ? 'stickers' : undefined
  if (favorites) query.set('view', 'favorites')
  else if (!packCategory || (category !== 'all' && category !== packCategory)) query.set('category', category)
  if (q.trim()) query.set('q', q.trim())
  if (owner) query.set('owner', owner)
  if (source) query.set('source', source)
  return query
}
