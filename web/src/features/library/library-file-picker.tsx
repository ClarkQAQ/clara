import { Check, ChevronLeft, ChevronRight, FolderPlus, Search } from 'lucide-react'
import { useRef, useState } from 'react'
import { Dialog } from '../../shared/ui/dialog'
import { isComposerFile, listComposerFiles, useComposerLibrary, type ComposerLibrarySelection } from '../chat/composer/attachments/composer-library'
import { useCursor } from '../../shared/lib/use-cursor'
import { NodeIcon } from './browser/library-node-icon'
import { libraryCreatorLabel, libraryNodeTitle, nodeLabels, type LibraryNode } from './library-nodes'
import { LibraryName } from './library-name'
import { TooltipButton } from '../../shared/ui/tooltip'

export function LibraryFilePicker({ close, pick }: { close: () => void; pick: (selection: ComposerLibrarySelection) => void }) {
  const [trail, setTrail] = useState<LibraryNode[]>([])
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState<Map<string, LibraryNode>>()
  const search = useRef<HTMLInputElement>(null)
  const parent = trail.at(-1)
  const term = query.trim()
  const list = useCursor<LibraryNode>(JSON.stringify([parent?.id, term]), async (cursor, signal) => {
    const page = await listComposerFiles(term, cursor, signal, parent?.id)
    return {items: term ? page.entries.filter(isComposerFile) : page.entries, cursor: page.nextCursor}
  }, term ? 150 : 0)

  function open(node: LibraryNode) {
    setTrail(items => term ? [node] : [...items, node])
    setQuery('')
  }

  const {submit, busy} = useComposerLibrary(selection => {
    pick(selection)
    close()
  })

  function choose(file: LibraryNode, multiple: boolean) {
    if (busy) return
    if (!selected && !multiple) return submit([file])
    setSelected(items => {
      const next = new Map(items)
      if (!next.delete(file.id)) next.set(file.id, file)
      return next
    })
  }

  return <Dialog title="从资料空间添加" close={close} initialFocus={search}>
    <label className="picker-search"><Search aria-hidden="true" />
      <input type="search" ref={search} aria-label="搜索资料空间" placeholder="搜索资料空间" value={query}
        onChange={event => setQuery(event.target.value)} />
    </label>
    <div className="file-picker-path">
      <TooltipButton type="button" className="icon" label="上一级" disabled={!parent && !term} onClick={() => {
        if (term) setQuery('')
        else setTrail(items => items.slice(0, -1))
      }}><ChevronLeft /></TooltipButton>
      <span className="file-picker-name">{term ? '搜索结果' : parent?.name ?? '资料空间'}</span>
      {!selected && <button type="button" className="chip" onClick={() => setSelected(new Map())}>多选</button>}
    </div>
    <div className="file-picker-list" aria-busy={busy} inert={busy}>
      {list.items.map(node => {
        const directory = node.kind === 'folder'
        const selectableFolder = node.kind === 'folder' && !node.scope
        const browse = directory && !(selectableFolder && selected)
        const checked = !browse && selected?.has(node.id)
        const title = libraryNodeTitle(node)
        return <div className="library-picker-row" key={node.id}>
          <button type="button" className="nav-row" aria-pressed={browse ? undefined : checked}
            onClick={event => browse ? open(node) : choose(node, event.ctrlKey || event.metaKey)}>
            <NodeIcon kind={node.kind} />
            <span className="file-picker-name">
              <LibraryName name={title} sharing={node.sharing} />
              <small>{nodeLabels[node.kind] ?? '文件'} · {libraryCreatorLabel(node)}</small>
            </span>
            {browse ? <ChevronRight aria-hidden="true" /> : checked && <Check aria-hidden="true" />}
          </button>
          {selectableFolder && !selected && <TooltipButton type="button" className="icon" label={'添加文件夹 ' + title}
            onClick={event => choose(node, event.ctrlKey || event.metaKey)}>
            <FolderPlus aria-hidden="true" />
          </TooltipButton>}
          {selectableFolder && selected && <TooltipButton type="button" className="icon"
            label={'浏览子项 ' + title} onClick={() => open(node)}>
            <ChevronRight aria-hidden="true" />
          </TooltipButton>}
        </div>
      })}
      {list.busy && <p className="subtle" role="status">正在读取…</p>}
      {list.error && <div className="file-picker-error" role="status">{list.error}
        <button type="button" className="chip" onClick={() => void list.refresh()}>重试</button></div>}
      {!list.items.length && !list.busy && !list.error && <p className="subtle">{term ? '没有匹配的条目' : '暂无条目'}</p>}
      {list.cursor && <button type="button" className="chip" disabled={list.busy} onClick={list.more}>加载更多</button>}
    </div>
    {selected && <div className="dialog-actions file-picker-selection">
      <span role="status">已选择 {selected.size} 项</span>
      <button type="button" className="chip" onClick={() => setSelected(undefined)}>取消多选</button>
      <button type="button" className="primary" disabled={busy || !selected.size} onClick={() => submit([...selected.values()])}>添加</button>
    </div>}
  </Dialog>
}
