import type { NodeList } from './use-library-entries'
import { useEffect, useRef, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { NodeIcon } from './library-node-icon'
import { errorMessage } from '../../../shared/errors/errors'
import { Dialog } from '../../../shared/ui/dialog'
import { libraryJSON, libraryNodeTitle, mutation, type LibraryNode } from '../library-nodes'

export type Relocation = { mode: 'copy' | 'move'; node: LibraryNode } | { mode: 'move-selection'; nodes: LibraryNode[] }
export function LibraryDestination({
  action,
  close,
  saved,
}: {
  action: Relocation
  close: () => void
  saved: () => void
}) {
  const node = action.mode === 'move-selection' ? undefined : action.node
  const copy = action.mode === 'copy'
  const wiki = node?.kind === 'page'
  const spaceId = node?.spaceId
  const excluded = new Set(action.mode === 'move-selection' ? action.nodes.map(item => item.id) : [action.node.id])
  const [trail, setTrail] = useState<LibraryNode[]>([])
  const folder = trail.at(-1)
  const parentId = folder?.id || 'root'
  const [rows, setRows] = useState<LibraryNode[]>([])
  const [cursor, setCursor] = useState('')
  const [pending, setPending] = useState(true)
  const [busy, setBusy] = useState(false)
  const [loadIssue, setLoadIssue] = useState('')
  const [submitIssue, setSubmitIssue] = useState('')
  const [retry, setRetry] = useState(0)
  const request = useRef<AbortController | undefined>(undefined)
  const submitting = useRef(false)
  const [name, setName] = useState(() => {
    if (action.mode !== 'copy') return ''
    const {kind, name} = action.node
    const ext = kind === 'folder' ? -1 : name.lastIndexOf('.')
    return ext > 0 ? name.slice(0, ext) + ' 副本' + name.slice(ext) : name + ' 副本'
  })
  const invalidDestination = pending || (wiki && !folder) ||
    (action.mode === 'move' && parentId === action.node.parentId) || (copy && !name.trim())
  useEffect(() => {
    const controller = new AbortController()
    if (wiki && spaceId)
      void libraryJSON<LibraryNode>('entry', { spaceId }, { signal: controller.signal })
        .then((space) => {
          if (!controller.signal.aborted) setTrail([space])
        })
        .catch((e) => {
          if (!controller.signal.aborted) {
            setLoadIssue(errorMessage(e))
            setPending(false)
          }
        })
    return () => controller.abort()
  }, [wiki, spaceId, retry])
  async function load(after: string, signal: AbortSignal) {
    setPending(true)
    setLoadIssue('')
    try {
      const params: Record<string, string> = { parentId }
      if (!wiki) params.onlyFolders = '1'
      if (action.mode === 'move-selection') params.owner = 'mine'
      if (after) params.cursor = after
      const page = await libraryJSON<NodeList>('entries', params, { signal })
      if (signal.aborted) return
      const options = page.entries.filter(n => !excluded.has(n.id) && (!wiki || n.kind === 'page'))
      setRows((before) => (after ? [...before, ...options] : options))
      setCursor(page.nextCursor || '')
    } catch (e) {
      if (!signal.aborted) setLoadIssue(errorMessage(e))
    } finally {
      if (!signal.aborted) setPending(false)
    }
  }
  useEffect(() => {
    const controller = new AbortController()
    request.current = controller
    setRows([])
    setCursor('')
    if (!wiki || folder) void load('', controller.signal)
    return () => controller.abort()
  }, [wiki, folder?.id, retry])
  function chooseFolder(nextTrail: LibraryNode[]) {
    setSubmitIssue('')
    setTrail(nextTrail)
  }
  async function submit() {
    if (invalidDestination || submitting.current) return
    submitting.current = true
    setBusy(true)
    setSubmitIssue('')
    try {
      if (action.mode === 'move-selection') {
        await libraryJSON('move', {}, mutation('POST', { ids: action.nodes.map(item => item.id), parentId }))
      } else if (action.mode === 'copy') {
        await libraryJSON('entry', { id: action.node.id }, mutation('POST', { action: 'copy', parentId, name: name.trim() }))
      } else {
        await libraryJSON('entry', { id: action.node.id }, mutation('PATCH', { parentId }))
      }
      saved()
    } catch (e) {
      setSubmitIssue(errorMessage(e))
    } finally {
      submitting.current = false
      setBusy(false)
    }
  }
  const title = action.mode === 'move-selection' ? `移动 ${action.nodes.length} 项` :
    (copy ? '复制' : '移动') + '「' + libraryNodeTitle(action.node) + '」'
  return (
    <Dialog title={title} close={close} closeDisabled={busy}>
      <form
        className="work-form"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        <nav aria-label="目标位置" className="node-crumbs">
          {!wiki && (
            <button type="button" disabled={busy} onClick={() => chooseFolder([])}>
              资料空间
            </button>
          )}
          {trail.map((part, i) => (
            <span key={part.id}>
              {(!wiki || i > 0) && <ChevronRight />}
              <button type="button" disabled={busy} onClick={() => chooseFolder(trail.slice(0, i + 1))}>
                {part.name}
              </button>
            </span>
          ))}
        </nav>
        <div className="folder-picker" aria-label="选择目标目录">
          {rows.map((n) => (
            <button type="button" key={n.id} className="nav-row" disabled={busy} onClick={() => chooseFolder([...trail, n])}>
              <NodeIcon kind={n.kind} />
              {n.name}
              <ChevronRight />
            </button>
          ))}
          {pending && <p role="status">正在读取…</p>}
          {cursor && (
            <button
              type="button"
              className="chip"
              disabled={pending || busy}
              onClick={() => {
                if (request.current) void load(cursor, request.current.signal)
              }}
            >
              加载更多
            </button>
          )}
        </div>
        {copy && (
          <label>
            副本名称
            <input name="name" required value={name} disabled={busy} onChange={(e) => setName(e.target.value)} />
          </label>
        )}
        {loadIssue && (
          <p role="alert">
            {loadIssue}{' '}
            <button type="button" className="chip" disabled={busy} onClick={() => setRetry((n) => n + 1)}>
              重新读取目录
            </button>
          </p>
        )}
        {submitIssue && <p role="alert">{submitIssue}</p>}
        <button className="primary" disabled={busy || invalidDestination}>
          {copy ? '复制到此处' : '移动到此处'}
        </button>
      </form>
    </Dialog>
  )
}
