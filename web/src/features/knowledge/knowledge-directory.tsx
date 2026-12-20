import { useDeferredValue, useState, type MouseEvent, type ReactNode } from 'react'
import { useKnowledgeSearch } from './knowledge-data'
import { knowledgePath, type KnowledgeRoute, type NavigateKnowledge } from './knowledge-route'
import { ChevronRightIcon, FileIcon } from '../../shared/ui/openai-icons'
import { WorkspaceBreadcrumbs, WorkspacePageHeader, WorkspacePageSearch } from '../../shared/ui/workspace-page'

export function KnowledgeLink({route, navigate, children, className, current}: {
  route: KnowledgeRoute; navigate: NavigateKnowledge; children: ReactNode; className?: string; current?: boolean
}) {
  function follow(event: MouseEvent<HTMLAnchorElement>) {
    if (event.button !== 0 || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey || event.defaultPrevented) return
    event.preventDefault()
    navigate(route)
  }
  return <a className={className} href={knowledgePath(route)} onClick={follow} aria-current={current ? 'page' : undefined}>{children}</a>
}

export function KnowledgeBreadcrumbs({current, navigate}: {current: string; navigate: NavigateKnowledge}) {
  return <WorkspaceBreadcrumbs items={[
    {id:'library', label:'资料空间', renderLink:text => <KnowledgeLink route={{}} navigate={navigate}>{text}</KnowledgeLink>},
    {id:'current', label:current},
  ]} />
}

export function DirectoryState({state}: {
  state: {busy: boolean; error: string; cursor?: string; refresh: () => void; more?: () => void}
}) {
  if (state.error) return <div className="wiki-state" role="status"><span>{state.error}</span><button className="chip" onClick={() => state.refresh()}>重试</button></div>
  if (state.busy) return <p className="subtle wiki-state" role="status">正在读取…</p>
  if (state.cursor && state.more) return <button className="chip wiki-more" onClick={state.more}>加载更多</button>
  return null
}

export function SearchResults({query, navigate}: {query: string; navigate: NavigateKnowledge}) {
  const search = useKnowledgeSearch(useDeferredValue(query))
  return <section aria-label="页面搜索结果">
    <ul className="wiki-page-list">{search.items.map(hit => hit.page && <li key={hit.page.id}>
      <KnowledgeLink route={{pageId:hit.page.id}} navigate={navigate} className="wiki-document-link">
        <FileIcon /><span><strong>{hit.page.title}</strong><small>{hit.snippet || hit.page.description}</small></span>
        <ChevronRightIcon />
      </KnowledgeLink>
    </li>)}</ul>
    {!search.busy && !search.error && !search.items.length && <p className="wiki-empty">没有匹配的页面</p>}
    <DirectoryState state={search} />
  </section>
}

export function SpaceSearch({navigate}: {navigate: NavigateKnowledge}) {
  const [search, setSearch] = useState('')
  return <section className="knowledge-screen wiki-search-screen workspace-page" aria-label="搜索页面">
    <KnowledgeBreadcrumbs current="搜索页面" navigate={navigate} />
    <WorkspacePageHeader heading={<h1>搜索页面</h1>} actions={
      <WorkspacePageSearch aria-label="搜索页面" value={search} onChange={event => setSearch(event.target.value)} />
    } />
    {search.trim() && <SearchResults query={search} navigate={navigate} />}
  </section>
}
