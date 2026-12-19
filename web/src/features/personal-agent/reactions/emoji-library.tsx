import { useDeferredValue, useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { ChevronLeft, Hash, Search } from 'lucide-react'
import { type EmojiCatalog, defaultGroup, readRecentReactions, loadCatalog, recommendedReactions, recentGroup, categories } from './reaction-catalog'
import { EmojiGrid } from './emoji-grid'

export function EmojiLibrary({userEmoji, claraEmoji, recentKey, select, back}: {
  userEmoji?: string; claraEmoji?: string; recentKey?: string; select: (emoji: string) => void; back: () => void
}) {
  const [catalog, setCatalog] = useState<EmojiCatalog>()
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [group, setGroup] = useState(defaultGroup)
  const [recent] = useState(() => readRecentReactions(recentKey))
  const [query, setQuery] = useState('')
  const search = useDeferredValue(query.trim().toLowerCase())
  const grid = useRef<HTMLDivElement>(null)

  useEffect(() => {
    let active = true
    setFailed(false)
    void loadCatalog().then(value => {
      if (active) setCatalog(value)
    }).catch(() => {
      if (active) setFailed(true)
    })
    return () => { active = false }
  }, [attempt])

  const entries = useMemo(() => {
    const all = catalog?.groups.flatMap(item => item.entries) ?? recommendedReactions
    if (!search) {
      if (group === recentGroup) {
        const byEmoji = new Map(all.map(entry => [entry.emoji, entry]))
        return recent.flatMap(emoji => {
          const entry = byEmoji.get(emoji)
          return entry ? [entry] : []
        })
      }
      return catalog?.groups.find(item => item.id === group)?.entries ?? []
    }
    const terms = search.split(/\s+/)
    const canonical = catalog?.aliases[search] ?? search
    const best = all.find(entry => entry.emoji === canonical || entry.name.toLowerCase() === search)
    const matches = all.filter(entry => {
      const description = `${entry.emoji} ${entry.name} ${entry.keywords.join(' ')}`.toLowerCase()
      return entry !== best && terms.every(term => description.includes(term))
    })
    return best ? [best, ...matches] : matches
  }, [catalog, group, recent, search])

  function searchKey(event: KeyboardEvent<HTMLInputElement>) {
    if (!entries.length || event.nativeEvent.isComposing) return
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      grid.current?.querySelector<HTMLButtonElement>('button')?.focus()
    }
    if (event.key === 'Enter' && query.trim().toLowerCase() === search) {
      event.preventDefault()
      select(entries[0].emoji)
    }
  }

  return <>
    <div className="clara-reaction-search">
      <button className="clara-reaction-search-back" type="button" aria-label="返回快捷表情" title="返回快捷表情" onClick={back}><ChevronLeft aria-hidden="true" /></button>
      <label>
        <Search aria-hidden="true" />
        <input type="search" aria-label="搜索表情" placeholder="搜索表情" value={query} onChange={event => setQuery(event.target.value)} onKeyDown={searchKey} />
      </label>
    </div>
    <div className="clara-reaction-categories" role="group" aria-label="表情分类">
      {[recentGroup, ...(catalog?.groups.map(item => item.id) ?? [defaultGroup])].map(id => {
        const {label, icon: Icon} = categories[id] ?? {label: id, icon: Hash}
        return <button type="button" key={id} aria-label={label} title={label} aria-pressed={!query && id === group}
          onClick={() => {setGroup(id); setQuery('')}}><Icon aria-hidden="true" /></button>
      })}
    </div>
    <div className="clara-reaction-results" key={`${group}:${search}`}>
      {!search && group === defaultGroup && <>
        <h3>推荐</h3>
        <EmojiGrid label="推荐" items={recommendedReactions} recommended userEmoji={userEmoji} claraEmoji={claraEmoji} select={select} />
      </>}
      {!search && <h3>{categories[group]?.label ?? group}</h3>}
      {entries.length > 0 && <EmojiGrid label={search ? '搜索结果' : categories[group]?.label ?? group}
        items={entries} grid={grid} userEmoji={userEmoji} claraEmoji={claraEmoji} select={select} />}
      {failed ? <div className="clara-reaction-load-error"><p role="status">表情列表加载失败</p><button type="button" onClick={() => setAttempt(value => value + 1)}>重试</button></div> :
        !catalog ? <p role="status">正在加载表情…</p> : entries.length === 0 &&
        <p role="status">{!search && group === recentGroup ? '暂无最近使用的表情' : '没有匹配的表情'}</p>}
    </div>
  </>
}
