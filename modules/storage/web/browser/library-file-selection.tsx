import { t } from '../../../../web/src/shared/i18n'
import { useLayoutEffect, useRef, useState } from 'react'
import { ArrowRight, Download, MoreHorizontal, X } from 'lucide-react'
import { api } from '../../../../web/src/shared/api/api'
import type { ConfirmActionOptions } from '../../../../web/src/shared/ui/dialog'
import { ComposeIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { SidebarMenu } from '../../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import '../assets/library-assets.css'

type DeleteTarget = {
  id: string
  path?: string
  recursive: boolean
  conversationFile?: boolean
}

export function useFileDeletion(target: (id: string) => DeleteTarget | undefined, refresh: () => void | Promise<void>) {
  const [ids, setIds] = useState(() => new Set<string>())
  const [busy, setBusy] = useState(false)
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [trashed, setTrashed] = useState(false)
  const pending = useRef(false)
  const focusCheckbox = useRef<HTMLInputElement>(null)
  const selected = Array.from(ids).flatMap(id => target(id) ?? [])

  function toggle(id: string, checked?: boolean) {
    setTrashed(false)
    setIds((current) => {
      const next = new Set(current)
      if (checked ?? !current.has(id)) next.add(id)
      else next.delete(id)
      return next
    })
  }

  function retain(available: Pick<ReadonlySet<string>, 'has'>) {
    setIds(current => {
      const next = new Set([...current].filter(id => available.has(id)))
      return next.size === current.size ? current : next
    })
  }

  function clear() {
    setIds(new Set())
    setTrashed(false)
  }

  async function remove(targets: DeleteTarget[]) {
    if (pending.current || targets.length === 0) return
    pending.current = true
    setBusy(true)
    setTrashed(false)
    try {
      await api.deleteFiles({ files: targets })
      setIds((current) => {
        const next = new Set(current)
        for (const file of targets) next.delete(file.id)
        return next
      })
      setTrashed(true)
      await refresh()
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  function confirm(targets: DeleteTarget[]) {
    const includesFolders = targets.some((file) => file.recursive)
    setAction({
      title: t('knowledge.trash'),
      description: includesFolders
        ? t('library.trashItemsWarning', { count: targets.length })
        : t('library.trashFiles', { count: targets.length }),
      label: t('knowledge.trash'),
      danger: true,
      run: () => remove(targets),
    })
  }

  return {
    ids,
    selected,
    busy,
    action,
    status: trashed ? t('library.trashed') : '',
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
      <div className="library-file-selection" role="group" aria-label={t('library.selection.title')}>
        <span role="status">{t('library.selection.count', { count: selected.length })}</span>
        <button type="button" className="primary inline" disabled={busy} onClick={startChat}>
          <ComposeIcon aria-hidden="true" />
          {t('library.startChat')}
        </button>
        <button type="button" className="chip" disabled={busy || downloading} onClick={download}>
          <Download aria-hidden="true" />{t('library.export')}
        </button>
        {!chatOnly && <>
          <button type="button" className="chip danger" disabled={busy || downloading} onClick={() => selection.confirm(selected)}>
            <TrashIcon aria-hidden="true" />
            {t('knowledge.trash')}
          </button>
          <TooltipButton className="icon" label={t('library.more')} side="above" aria-haspopup="menu" aria-expanded={!!menu}
            disabled={busy} onClick={event => setMenu(menu ? undefined : event.currentTarget)}>
            <MoreHorizontal aria-hidden="true" />
          </TooltipButton>
        </>}
        <TooltipButton className="icon" label={t('library.clear')} side="above" disabled={busy} onClick={clear}>
          <X aria-hidden="true" />
        </TooltipButton>
      </div>
      {!chatOnly && menu && <SidebarMenu anchor={menu} label={t('library.selection.actions')} compact preferAbove align="end"
        close={() => setMenu(undefined)} items={[{
          id: 'move', label: t('library.move'), icon: <ArrowRight aria-hidden="true" />,
          action: () => {
            setMenu(undefined)
            menu.focus({preventScroll: true})
            move()
          },
        }]} />}
    </div>
  )
}
