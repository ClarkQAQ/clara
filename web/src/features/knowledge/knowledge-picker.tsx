import { useDeferredValue, useState } from 'react'
import { Dialog } from '../../shared/ui/dialog'
import { type KnowledgeSelection } from './knowledge-api'
import { useKnowledgeSearch, useKnowledgeSpaces } from './knowledge-data'
import { FileIcon, SearchIcon, StackIcon } from '../../shared/ui/openai-icons'

export function KnowledgePicker({title, spaceId, spacesOnly = false, exclude, pick, close}: {
  title: string; spaceId?: string; spacesOnly?: boolean; exclude?: string;
  pick: (value: KnowledgeSelection) => void; close: () => void
}) {
  const [query,setQuery] = useState('')
  const term = useDeferredValue(query.trim())
  const spaces = useKnowledgeSpaces()
  const pages = useKnowledgeSearch(spacesOnly ? '' : term, spaceId ? [spaceId] : [])
  const displayed = spacesOnly || !term ? spaces : pages
  const searchLabel = spacesOnly ? '查找空间' : '查找 Wiki 页面'
  const items = spacesOnly || !term ?
    spaces.items.filter(item => !item.deletedAt && !item.invited && (!spaceId || spaceId === item.id) &&
      item.name.toLocaleLowerCase().includes(term.toLocaleLowerCase()))
      .map(item => ({spaceId:item.id,pageId:'',title:item.name,description:item.description})) :
    pages.items.flatMap(hit => hit.page?.id && hit.page.id !== exclude ?
      [{spaceId:hit.page.spaceId,pageId:hit.page.id,title:hit.page.title,spaceName:hit.spaceName,description:hit.page.description}] : [])
  return <Dialog title={title} close={close}>
    <label className="picker-search"><SearchIcon /><input autoFocus aria-label={searchLabel} placeholder={searchLabel}
      value={query} onChange={event => setQuery(event.target.value)} /></label>
    <div className="file-picker-list wiki-picker-list">
      {items.map(item => <button key={item.pageId || item.spaceId} className="nav-row" type="button"
        onClick={() => {pick(item);close()}}>{item.pageId ? <FileIcon /> : <StackIcon />}
        <span>{item.title}</span>{'spaceName' in item && <small className="subtle">{String(item.spaceName || '')}</small>}
      </button>)}
      {displayed.busy && <p className="subtle" role="status">正在读取…</p>}
      {!displayed.busy && !displayed.error && !items.length && <p className="subtle">{term ? '没有匹配内容' : '暂无可用空间'}</p>}
      {displayed.error && <button className="chip" type="button" onClick={() => void displayed.refresh()}>重试</button>}
      {displayed.cursor && <button className="chip" type="button" disabled={displayed.busy} onClick={displayed.more}>加载更多</button>}
    </div>
  </Dialog>
}
