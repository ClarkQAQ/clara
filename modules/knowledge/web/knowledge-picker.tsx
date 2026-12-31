import { t } from '../../../web/src/shared/i18n'
import { useDeferredValue, useState } from 'react'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { type KnowledgeSelection } from './knowledge-api'
import { useKnowledgeSearch } from './knowledge-data'
import { FileIcon, SearchIcon } from '../../../web/src/shared/ui/openai-icons'

export function KnowledgePicker({title, exclude, pick, close}: {
  title: string; exclude?: string;
  pick: (value: KnowledgeSelection) => void; close: () => void
}) {
  const [query,setQuery] = useState('')
  const term = useDeferredValue(query.trim())
  const displayed = useKnowledgeSearch(term)
  const searchLabel = t('knowledge.find')
  const items = displayed.items.flatMap(hit => hit.page?.id && hit.page.id !== exclude ?
    [{pageId:hit.page.id,title:hit.page.title,description:hit.page.description}] : [])
  return <Dialog title={title} close={close}>
    <label className="picker-search"><SearchIcon /><input autoFocus aria-label={searchLabel} placeholder={searchLabel}
      value={query} onChange={event => setQuery(event.target.value)} /></label>
    <div className="file-picker-list wiki-picker-list">
      {items.map(item => <button key={item.pageId} className="nav-row" type="button"
        onClick={() => {pick(item);close()}}><FileIcon />
        <span>{item.title}</span>{item.description && <small className="subtle">{item.description}</small>}
      </button>)}
      {displayed.busy && <p className="subtle" role="status">{t('common.loading')}</p>}
      {!displayed.busy && !displayed.error && !items.length && <p className="subtle">{term ? t('knowledge.noMatch') : t('knowledge.noPages')}</p>}
      {displayed.error && <button className="chip" type="button" onClick={() => void displayed.refresh()}>{t('common.retry')}</button>}
      {displayed.cursor && <button className="chip" type="button" disabled={displayed.busy} onClick={displayed.more}>{t('knowledge.loadMore')}</button>}
    </div>
  </Dialog>
}
