import { useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight, Download, MoreHorizontal, X } from 'lucide-react'
import { api } from '../../../shared/api/api'
import type { ConfirmActionOptions } from '../../../shared/ui/dialog'
import { ComposeIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { SidebarMenu } from '../../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../../shared/ui/tooltip'
import '../assets/library-assets.css'

type DeleteTarget = {
  id: string
  path?: string
  recursive: boolean
  conversationFile?: boolean
}

export function useFileDeletion(files: DeleteTarget[], refresh: () => void | Promise<void>) {
  const [ids, setIds] = useState(() => new Set<string>())
  const [busy, setBusy] = useState(false)
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [status, setStatus] = useState('')
  const pending = useRef(false)
  const focusCheckbox = useRef<HTMLInputElement>(null)
  const selected = files.filter((file) => ids.has(file.id))

  function toggle(id: string, checked?: boolean) {
    setStatus('')
    setIds((current) => {
      const next = new Set(current)
      if (checked ?? !current.has(id)) next.add(id)
      else next.delete(id)
      return next
    })
  }

  function retain(available: ReadonlySet<string>) {
    setIds(current => {
      const next = new Set([...current].filter(id => available.has(id)))
      return next.size === current.size ? current : next
    })
  }

  function clear() {
    setIds(new Set())
    setStatus('')
  }

  async function remove(targets: DeleteTarget[]) {
    if (pending.current || targets.length === 0) return
    pending.current = true
    setBusy(true)
    setStatus('')
    try {
      await api.deleteFiles({ files: targets })
      setIds((current) => {
        const next = new Set(current)
        for (const file of targets) next.delete(file.id)
        return next
      })
      setStatus('已移到回收站')
      await refresh()
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  function confirm(targets: DeleteTarget[]) {
    const includesFolders = targets.some((file) => file.recursive)
    setAction({
      title: '移到回收站',
      description: includesFolders
        ? `将所选 ${targets.length} 项移到回收站？所选文件夹中的内容也会被移入回收站。`
        : `将所选 ${targets.length} 个文件移到回收站？`,
      label: '移到回收站',
      danger: true,
      run: () => remove(targets),
    })
  }

  return {
    ids,
    selected,
    busy,
    action,
    status,
    clear,
    toggle,
    retain,
    confirm,
    focusCheckbox,
    close: () => setAction(undefined),
  }
}

export function FileSelectionActions({ selection, clear, startChat, starting, chatOnly, download, downloading, move }: {
  selection: ReturnType<typeof useFileDeletion>
  clear: () => void
  startChat: () => void
  starting: boolean
  chatOnly: boolean
  download: () => void
  downloading: boolean
  move: () => void
}) {
  const { selected } = selection
  const busy = selection.busy || starting
  const [menu, setMenu] = useState<HTMLButtonElement>()
  const region = useRef<HTMLDivElement>(null)
  const includesFolders = selected.some(file => file.recursive)
  const folderHint = includesFolders ? '所选项目包含文件夹' : undefined

  useLayoutEffect(() => {
    const toolbar = region.current
    const scroller = toolbar?.parentElement
    if (!toolbar || !scroller) return
    const update = () => { scroller.style.scrollPaddingBlockEnd = `${toolbar.offsetHeight}px` }
    update()
    const observer = new ResizeObserver(update)
    observer.observe(toolbar)
    return () => {
      observer.disconnect()
      scroller.style.removeProperty('scroll-padding-block-end')
    }
  }, [])

  return (
    <div className="library-file-selection-region" ref={region}>
      <div className="library-file-selection" role="group" aria-label="所选项目">
        <span role="status">已选择 {selected.length} 项</span>
        <button type="button" className="primary inline" disabled={busy} onClick={startChat}>
          <ComposeIcon aria-hidden="true" />
          开始聊天
        </button>
        {!chatOnly && <>
          <button type="button" className="chip" disabled={busy || downloading || includesFolders}
            title={folderHint} onClick={download}>
            <Download aria-hidden="true" />
            {downloading ? '下载中…' : '下载'}
          </button>
          <button type="button" className="chip danger" disabled={busy || downloading} onClick={() => selection.confirm(selected)}>
            <TrashIcon aria-hidden="true" />
            移到回收站
          </button>
          <TooltipButton className="icon" label="更多操作" side="above" aria-haspopup="menu" aria-expanded={!!menu}
            disabled={busy} onClick={event => setMenu(menu ? undefined : event.currentTarget)}>
            <MoreHorizontal aria-hidden="true" />
          </TooltipButton>
        </>}
        <TooltipButton className="icon" label="清除选择" side="above" disabled={busy} onClick={clear}>
          <X aria-hidden="true" />
        </TooltipButton>
      </div>
      {!chatOnly && menu && <SidebarMenu anchor={menu} label="所选项目的更多操作" compact preferAbove align="end"
        close={() => setMenu(undefined)} items={[{
          id: 'move', label: '移动', icon: <ArrowRight aria-hidden="true" />,
          action: () => {
            setMenu(undefined)
            menu.focus({preventScroll: true})
            move()
          },
        }]} />}
    </div>
  )
}
