import { useRef, useState } from 'react'
import { Check, ChevronLeft, ChevronRight, File, Folder, FolderPlus, Search } from 'lucide-react'
import { api } from '../../shared/api/api'
import { useCursor } from '../../shared/lib/use-cursor'
import { Dialog } from '../../shared/ui/dialog'
import { TooltipButton } from '../../shared/ui/tooltip'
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
  }, query ? 150 : 0)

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

  return <Dialog title={includeFolders ? '从项目文件夹添加' : '从资料库添加'} close={close}>
    <div className="picker-search"><Search aria-hidden="true" />
      <input ref={search} aria-label="搜索资料库" value={term} onChange={event => setTerm(event.target.value)} />
    </div>
    <div className="file-picker-path">
      <button type="button" className="icon" aria-label="上一级" disabled={path === root} onClick={() => setPath(parentPath(path))}>
        <ChevronLeft aria-hidden="true" />
      </button><span className="file-picker-name">{path}</span>
      {includeFolders && !selected && <button type="button" className="chip" onClick={() => setSelected(new Map())}>多选</button>}
    </div>
    <div className="file-picker-list">
      {!busy && !error && !items.length && <p className="subtle">没有匹配的文件</p>}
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
            ? <TooltipButton className="icon" label={'浏览子项 ' + name} onClick={() => open(file.path)}><ChevronRight aria-hidden="true" /></TooltipButton>
            : <TooltipButton className="icon" label={'添加文件夹 ' + name} onClick={event => choose(attachment, event.ctrlKey || event.metaKey)}><FolderPlus aria-hidden="true" /></TooltipButton>)}
        </div>
      })}
      {busy && <p className="subtle" role="status">正在读取文件…</p>}
      {error ? <div className="file-picker-error" role="status">
        {error}<button type="button" className="chip" onClick={() => void refresh(cursor)}>重试</button>
      </div> : cursor && <button type="button" className="chip" disabled={busy} onClick={more}>加载更多</button>}
    </div>
    {selected && <div className="dialog-actions file-picker-selection">
      <span role="status">已选择 {selected.size} {includeFolders ? '项' : '个文件'}</span>
      <button type="button" className="chip" onClick={() => {
        setSelected(undefined)
        search.current?.focus()
      }}>取消多选</button>
      <button type="button" className="primary" disabled={!selected.size} onClick={() => submit([...selected.values()])}>添加</button>
    </div>}
  </Dialog>
}
