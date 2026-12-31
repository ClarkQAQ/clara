import { t } from '../../../web/src/shared/i18n'
import { useRef, useState } from 'react'
import { Check, ChevronLeft, ChevronRight, File, Folder, FolderPlus, Search } from 'lucide-react'
import { api } from '../../../web/src/shared/api/api'
import { useCursor } from '../../../web/src/shared/lib/use-cursor'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { projectAttachment } from './library-nodes'

type FileSelection = ReturnType<typeof projectAttachment>

function parentPath(path: string) {
  return path.slice(0, path.lastIndexOf('/')) || '/'
}

export function FilePicker({ close, pick, root = '/', includeFolders = false }: {
  close: () => void; pick: (files: FileSelection[]) => void; root?: string; includeFolders?: boolean
}) {
  const [path, setPath] = useState(root)
  const [term, setTerm] = useState('')
  const [selected, setSelected] = useState<Map<string, FileSelection>>()
  const search = useRef<HTMLInputElement>(null)
  const query = term.trim()
  const {items, busy, error, refresh, cursor, more} = useCursor(JSON.stringify([path, query]), async (cursor, signal) => {
    const result = await api.listFiles({path, term: query, cursor, limit: 50}, {signal})
    return {items: result.files, cursor: result.nextCursor}
  }, query ? 150 : 0, 'clara:library-changed')

  function submit(files: FileSelection[]) {
    pick(files)
    close()
  }

  function choose(file: FileSelection, multiple: boolean) {
    if (!selected && !multiple) return submit([file])
    setSelected(current => {
      const next = new Map(current)
      if (!next.delete(file.path)) next.set(file.path, file)
      return next
    })
  }

  function open(folder: string) {
    setPath(folder)
    setTerm('')
  }

  return <Dialog title={includeFolders ? t('library.fromProject') : t('library.fromFiles')} close={close}>
    <div className="picker-search"><Search aria-hidden="true" />
      <input ref={search} aria-label={t('library.findFiles')} value={term} onChange={event => setTerm(event.target.value)} />
    </div>
    <div className="file-picker-path">
      <button type="button" className="icon" aria-label={t('library.up')} disabled={path === root} onClick={() => setPath(parentPath(path))}>
        <ChevronLeft aria-hidden="true" />
      </button><span className="file-picker-name">{path}</span>
      {includeFolders && !selected && <button type="button" className="chip" onClick={() => setSelected(new Map())}>{t('library.multi')}</button>}
    </div>
    <div className="file-picker-list">
      {!busy && !error && !items.length && <p className="subtle">{t('library.noFiles')}</p>}
      {items.map(file => {
        const parent = parentPath(file.path)
        const attachment = projectAttachment(file)
        const name = attachment.name
        const selectableFolder = includeFolders && attachment.directory
        const browse = file.directory && !(selectableFolder && selected)
        const checked = !browse && selected?.has(attachment.path)
        return <div className="library-picker-row" key={file.path}>
          <button type="button" className="nav-row" aria-pressed={browse ? undefined : checked}
            onClick={event => browse ? open(file.path) : choose(attachment, event.ctrlKey || event.metaKey)}>
            {file.directory ? <Folder aria-hidden="true" /> : <File aria-hidden="true" />}
            <span className="file-picker-name">
              {name}
              {parent !== path && <small>{parent}</small>}
            </span>
            {browse && includeFolders ? <ChevronRight aria-hidden="true" /> : checked && <Check size={18} aria-hidden="true" />}
          </button>
          {selectableFolder && (selected
            ? <TooltipButton className="icon" label={t('library.browse', { name })} onClick={() => open(file.path)}><ChevronRight aria-hidden="true" /></TooltipButton>
            : <TooltipButton className="icon" label={t('library.addFolder', { name })} onClick={event => choose(attachment, event.ctrlKey || event.metaKey)}><FolderPlus aria-hidden="true" /></TooltipButton>)}
        </div>
      })}
      {busy && <p className="subtle" role="status">{t('library.loadingFile')}</p>}
      {error ? <div className="file-picker-error" role="status">
        {error}<button type="button" className="chip" onClick={() => void refresh(cursor)}>{t('common.retry')}</button>
      </div> : cursor && <button type="button" className="chip" disabled={busy} onClick={more}>{t('knowledge.loadMore')}</button>}
    </div>
    {selected && <div className="dialog-actions file-picker-selection">
      <span role="status">{t(includeFolders ? 'library.selection.count' : 'library.selectedFiles', { count: selected.size })}</span>
      <button type="button" className="chip" onClick={() => {
        setSelected(undefined)
        search.current?.focus()
      }}>{t('library.cancelMulti')}</button>
      <button type="button" className="primary" disabled={!selected.size} onClick={() => submit([...selected.values()])}>{t('common.add')}</button>
    </div>}
  </Dialog>
}
