import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import type { NodeList } from './use-library-entries'
import { useEffect, useRef, useState } from 'react'
import { ChevronRight, FolderPlus } from 'lucide-react'
import { NodeIcon } from './library-node-icon'
import { LibraryName } from '../library-name'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { libraryJSON, libraryNodeTitle, libraryTrail, mutation, type LibraryNode } from '../library-nodes'

export type Relocation = { mode: 'copy' | 'move'; node: LibraryNode } | { mode: 'move-selection'; nodes: LibraryNode[] }
type FolderChoice = { mode: 'choose'; title: string; current: string; select: (id: string) => Promise<void> }

export function LibraryDestination({
  action,
  close,
  saved,
}: {
  action: Relocation | FolderChoice
  close: () => void
  saved: () => void
}) {
  const copy = action.mode === 'copy'
  const excluded = new Set(action.mode === 'move-selection' ? action.nodes.map(item => item.id) : action.mode === 'choose' ? [] : [action.node.id])
  const [newFolder, setNewFolder] = useState<string>()
  const [loadedTrail, setTrail] = useState<LibraryNode[] | undefined>()
  const trail = loadedTrail ?? []
  const initialId = !loadedTrail && action.mode === 'choose' ? action.current : ''
  const parentId = trail.at(-1)?.id || initialId || 'root'
  const [rows, setRows] = useState<LibraryNode[]>([])
  const [cursor, setCursor] = useState('')
  const [pending, setPending] = useState(true)
  const [busy, setBusy] = useState(false)
  const [loadIssue, setLoadIssue] = useErrorMessage()
  const [submitIssue, setSubmitIssue] = useErrorMessage()
  const [retry, setRetry] = useState(0)
  const request = useRef<AbortController | undefined>(undefined)
  const submitting = useRef(false)
  const [name, setName] = useState(() => {
    if (action.mode !== 'copy') return ''
    const {kind, name} = action.node
    const ext = kind === 'folder' ? -1 : name.lastIndexOf('.')
    return ext > 0 ? t('library.copyExtension', { name: name.slice(0, ext), extension: name.slice(ext) }) : t('library.copyName', { name })
  })
  const invalidDestination = pending || (!!initialId && !!loadIssue) || (newFolder !== undefined && !newFolder.trim()) ||
    (action.mode === 'move' && parentId === action.node.parentId) || (copy && !name.trim())
  async function load(after: string, signal: AbortSignal) {
    setPending(true)
    setLoadIssue(undefined)
    try {
      const params: Record<string, string> = { parentId }
      params.onlyFolders = '1'
      if (action.mode === 'move-selection') params.owner = 'mine'
      if (after) params.cursor = after
      const [page, initialTrail] = await Promise.all([
        libraryJSON<NodeList>('entries', params, { signal }),
        initialId ? libraryTrail(initialId, signal) : undefined,
      ])
      if (signal.aborted) return
      if (initialTrail) setTrail(initialTrail)
      const options = page.entries.filter(n => !excluded.has(n.id))
      setRows((before) => (after ? [...before, ...options] : options))
      setCursor(page.nextCursor || '')
    } catch (e) {
      if (!signal.aborted) setLoadIssue(e)
    } finally {
      if (!signal.aborted) setPending(false)
    }
  }
  useEffect(() => {
    const controller = new AbortController()
    request.current = controller
    setRows([])
    setCursor('')
    void load('', controller.signal)
    return () => controller.abort()
  }, [parentId, retry])
  function chooseFolder(nextTrail: LibraryNode[]) {
    setSubmitIssue(undefined)
    setNewFolder(undefined)
    setTrail(nextTrail)
  }
  async function submit(reset = false) {
    if ((!reset && invalidDestination) || submitting.current) return
    submitting.current = true
    setBusy(true)
    setSubmitIssue(undefined)
    try {
      if (action.mode === 'choose') {
        if (newFolder !== undefined) {
          const created = await libraryJSON<LibraryNode>('entry', {}, mutation('POST', {kind: 'folder', parentId, name: newFolder.trim()}))
          chooseFolder([...trail, created])
          return
        }
        await action.select(reset ? '' : parentId)
      } else if (action.mode === 'move-selection') {
        await libraryJSON('move', {}, mutation('POST', { ids: action.nodes.map(item => item.id), parentId }))
      } else if (action.mode === 'copy') {
        await libraryJSON('entry', { id: action.node.id }, mutation('POST', { action: 'copy', parentId, name: name.trim() }))
      } else {
        await libraryJSON('entry', { id: action.node.id }, mutation('PATCH', { parentId }))
      }
      saved()
    } catch (e) {
      setSubmitIssue(e)
    } finally {
      submitting.current = false
      setBusy(false)
    }
  }
  const title = action.mode === 'choose' ? action.title : action.mode === 'move-selection' ? t('library.moveCount', { count: action.nodes.length }) :
    t(copy ? 'library.copyEntry' : 'library.moveEntry', { name: libraryNodeTitle(action.node) })
  return (
    <Dialog title={title} close={close} closeDisabled={busy}
      headerActions={action.mode === 'choose' && newFolder === undefined &&
        <TooltipButton className="icon" label={t('chat.project.newFolder')} disabled={busy || pending || !!loadIssue} onClick={() => setNewFolder('')}>
          <FolderPlus aria-hidden="true" />
        </TooltipButton>}>
      <form
        className="work-form"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        <nav aria-label={t('library.destination')} className="node-crumbs">
          <button type="button" disabled={busy} onClick={() => chooseFolder([])}>{t('app.library')}</button>
          {trail.map((part, i) => (
            <span key={part.id}>
              <ChevronRight />
              <button type="button" disabled={busy} onClick={() => chooseFolder(trail.slice(0, i + 1))}>
                {part.name}
              </button>
            </span>
          ))}
        </nav>
        <div className={action.mode === 'choose' ? 'folder-picker file-picker-list' : 'folder-picker'} aria-label={t('library.chooseFolder')}>
          {rows.map((n) => (
            <button type="button" key={n.id} className="nav-row" disabled={busy} onClick={() => chooseFolder([...trail, n])}>
              <NodeIcon kind={n.kind} />
              <LibraryName name={n.name} sharing={n.sharing} />
              <ChevronRight />
            </button>
          ))}
          {pending && <p role="status">{t('common.loading')}</p>}
          {cursor && (
            <button
              type="button"
              className="chip"
              disabled={pending || busy}
              onClick={() => {
                if (request.current) void load(cursor, request.current.signal)
              }}
            >{t('knowledge.loadMore')}</button>
          )}
        </div>
        {newFolder !== undefined && <label>
          {t('chat.project.folderName')}
          <input autoFocus required value={newFolder} disabled={busy} onChange={event => setNewFolder(event.target.value)} />
        </label>}
        {copy && (
          <label>
            {t('library.copyTitle')}
            <input name="name" required value={name} disabled={busy} onChange={(e) => setName(e.target.value)} />
          </label>
        )}
        {loadIssue && (
          <p role="alert">
            {loadIssue}{' '}
            <button type="button" className="chip" disabled={busy} onClick={() => setRetry((n) => n + 1)}>{t('library.reloadFolder')}</button>
          </p>
        )}
        {submitIssue && <p role="alert">{submitIssue}</p>}
        {action.mode === 'choose' ? <div className="dialog-actions">
          {newFolder === undefined
            ? <button type="button" className="chip" disabled={busy} onClick={() => void submit(true)}>{t('settings.restoreDefaults')}</button>
            : <button type="button" className="chip" disabled={busy} onClick={() => chooseFolder(trail)}>{t('common.cancel')}</button>}
          <button className="primary" disabled={busy || invalidDestination}>
            {busy ? t('common.saving') : newFolder === undefined ? t('chat.project.useFolder') : t('common.create')}
          </button>
        </div> : <button className="primary" disabled={busy || invalidDestination}>
          {copy ? t('library.copyHere') : t('library.moveHere')}
        </button>}
      </form>
    </Dialog>
  )
}
