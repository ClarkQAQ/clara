import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { LibraryNode } from '../library-nodes'

export const categories = () => [
  ['all', t('common.all')], ['folders', t('documents.folder')], ['pages', t('knowledge.page')], ['skills', t('knowledge.skill')],
  ['memory', t('knowledge.memory')], ['media', t('library.media')], ['documents', t('library.documents')],
] as const
export const sortOptions = () => [['modified', t('library.modified')], ['natural', t('library.natural')]] as const

const categoryIDs = categories().map(([id]) => id)
const sortIDs = sortOptions().map(([id]) => id)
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
  if (favorites) query.set('view', 'favorites')
  else query.set('category', category)
  if (q.trim()) query.set('q', q.trim())
  if (owner) query.set('owner', owner)
  if (source) query.set('source', source)
  return query
}
