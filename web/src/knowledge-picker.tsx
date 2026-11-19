import { useDeferredValue, useState } from 'react'
import { BookOpen, FileText, Search } from 'lucide-react'
import { Dialog } from './dialog'
import { type KnowledgeSelection } from './knowledge-api'
import { useKnowledgeSearch, useKnowledgeSpaces } from './knowledge-data'

export function KnowledgePicker({title, spaceId, spacesOnly = false, exclude, pick, close}: {
  title: string; spaceId?: string; spacesOnly?: boolean; exclude?: string;
  pick: (value: KnowledgeSelection) => void; close: () => void
}) {
  const [query,setQuery] = useState('')
  const term = useDeferredValue(query.trim())
  const spaces = useKnowledgeSpaces()
  const pages = useKnowledgeSearch(spacesOnly ? '' : term, spaceId ? [spaceId] : [])
  const displayed = spacesOnly || !term ? spaces : pages
  const items = spacesOnly || !term ?
    spaces.items.filter(item => !item.deletedAt && !item.invited && (!spaceId || spaceId === item.id) &&
      item.name.toLocaleLowerCase().includes(term.toLocaleLowerCase()))
      .map(item => ({spaceId:item.id,pageId:'',title:item.name})) :
    pages.items.flatMap(hit => hit.page?.id && hit.page.id !== exclude ?
      [{spaceId:hit.page.spaceId,pageId:hit.page.id,title:hit.page.title,spaceName:hit.spaceName}] : [])
  return <Dialog title={title} close={close}>
    <label className="picker-search"><Search aria-hidden="true" /><input autoFocus aria-label={spacesOnly ? '查找空间' : '查找 Wiki 页面'}
      value={query} onChange={event => setQuery(event.target.value)} /></label>
    <div className="file-picker-list wiki-picker-list">
      {!spacesOnly && !term && <p className="subtle">{spaceId ? '输入名称查找此空间中的页面。' : '输入名称查找页面，或选取下方的整个空间。'}</p>}
      {items.map(item => <button key={item.pageId || item.spaceId} className="nav-row" type="button"
        onClick={() => {pick(item);close()}}>{item.pageId ? <FileText /> : <BookOpen />}
        <span>{item.title}</span>{'spaceName' in item && <small className="subtle">{String(item.spaceName || '')}</small>}
      </button>)}
      {displayed.busy && <p className="subtle" role="status">正在读取…</p>}
      {!displayed.busy && !displayed.error && (spacesOnly || !!term) && !items.length && <p className="subtle">没有匹配内容</p>}
      {displayed.error && <button className="chip" type="button" onClick={() => void displayed.refresh()}>重试</button>}
      {displayed.cursor && <button className="chip" type="button" disabled={displayed.busy} onClick={displayed.more}>加载更多</button>}
    </div>
  </Dialog>
}
