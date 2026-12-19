import { useDeferredValue, useState, type MouseEvent, type ReactNode } from 'react'
import { formatAccountTime } from '../../shared/lib/account-time'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { knowledgeApi } from './knowledge-api'
import { useKnowledgeSearch } from './knowledge-data'
import { useCursor } from '../../shared/lib/use-cursor'
import { knowledgePath, type KnowledgeRoute, type NavigateKnowledge } from './knowledge-route'
import { ChevronRightIcon, FileIcon, FolderOpenIcon } from '../../shared/ui/openai-icons'
import { usePreferences } from '../../shared/preferences/preferences-context'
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

export function SearchResults({query, spaceIds, navigate}: {query: string; spaceIds: string[]; navigate: NavigateKnowledge}) {
  const search = useKnowledgeSearch(useDeferredValue(query), spaceIds)
  return <section aria-label="页面搜索结果">
    <ul className="wiki-page-list">{search.items.map(hit => hit.page && <li key={hit.page.id}>
      <KnowledgeLink route={{spaceId:hit.page.spaceId,pageId:hit.page.id}} navigate={navigate} className="wiki-document-link">
        <FileIcon /><span><strong>{hit.page.title}</strong><small>{hit.snippet || hit.page.description || hit.spaceName}</small></span>
        {hit.spaceName && <small className="wiki-row-meta">{hit.spaceName}</small>}<ChevronRightIcon />
      </KnowledgeLink>
    </li>)}</ul>
    {!search.busy && !search.error && !search.items.length && <p className="wiki-empty">没有匹配的页面</p>}
    <DirectoryState state={search} />
  </section>
}

export function SpaceSearch({navigate}: {navigate: NavigateKnowledge}) {
  const [search, setSearch] = useState('')
  return <section className="knowledge-screen wiki-search-screen workspace-page" aria-label="搜索空间页面">
    <KnowledgeBreadcrumbs current="搜索空间页面" navigate={navigate} />
    <WorkspacePageHeader heading={<h1>搜索空间页面</h1>} actions={
      <WorkspacePageSearch aria-label="搜索 Wiki 页面" value={search} onChange={event => setSearch(event.target.value)} />
    } />
    {search.trim() && <SearchResults query={search} spaceIds={[]} navigate={navigate} />}
  </section>
}

export function SpacePageList({spaceId, trash, navigate}: {spaceId: string; trash: boolean; navigate: NavigateKnowledge}) {
  const {timezone} = usePreferences()
  const date = (value: bigint) => value ? formatAccountTime(value, timezone, { dateStyle: 'medium' }) : ''
  const [restoring, setRestoring] = useState('')
  const report = useErrorReporter()
  const pages = useCursor(spaceId + ':' + trash, async (cursor, signal) => {
    const result = await knowledgeApi.listPages({spaceId, cursor, trash}, {signal})
    return {items:result.pages, cursor:result.nextCursor}
  })
  return <section className="wiki-space-contents" aria-label={trash ? '空间回收站' : '页面目录'}>
    {!!pages.items.length && !trash && <div className="wiki-space-list-heading" aria-hidden="true">
      <span>名称</span><span>更新时间</span>
    </div>}
    <ul className="wiki-page-list">{pages.items.map(page => <li key={page.id}>
      {trash ? <div className="wiki-document-link"><FileIcon /><span><strong>{page.title}</strong><small>{date(page.deletedAt)}</small></span>
        <button className="chip" disabled={!!restoring} onClick={async () => {
          setRestoring(page.id)
          try {await knowledgeApi.restorePage({spaceId,pageId:page.id});void pages.refresh()}
          catch (reason) {report(reason)} finally {setRestoring('')}
        }}>恢复页面</button></div> : <KnowledgeLink route={{spaceId,pageId:page.id}} navigate={navigate} className="wiki-document-link">
        <FileIcon /><span><strong>{page.title}</strong>{page.description && <small>{page.description}</small>}</span>
        <small className="wiki-row-meta">{date(page.updatedAt)}</small><ChevronRightIcon />
      </KnowledgeLink>}
    </li>)}</ul>
    {!pages.busy && !pages.error && !pages.items.length && <p className="wiki-empty"><FolderOpenIcon />{trash ? '没有已删除的页面' : '这个空间还没有页面'}</p>}
    <DirectoryState state={pages} />
  </section>
}
