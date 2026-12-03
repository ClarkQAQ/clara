import { useCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type FocusEvent, type KeyboardEvent } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { errorMessage } from './errors'
import { knowledgeApi } from './knowledge-api'
import { refreshKnowledgeDirectory } from './knowledge-data'
import type { KnowledgeSpace } from './rpc/cloud/v1/knowledge_spaces_pb'
import './knowledge-page-metadata.css'

export type KnowledgeSpaceTitleStatus = {dirty: boolean; busy: boolean}

type Draft = {original: string; name: string}
type SaveError = {message: string; retry?: boolean}

const encoder = new TextEncoder()

export default function KnowledgeSpaceTitle({space, onChange, onStatus}: {
  space: KnowledgeSpace
  onChange: (updated: KnowledgeSpace) => void
  onStatus?: (status: KnowledgeSpaceTitleStatus) => void
}) {
  const [draft, setDraft] = useState<Draft>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<SaveError>()
  const [conflict, setConflict] = useState<KnowledgeSpace>()
  const active = useRef<Draft>(undefined)
  const request = useRef<AbortController>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const returnFocus = useRef(false)
  const composing = useRef(false)
  const saveAfterComposition = useRef(false)
  const editable = space.role === 'owner'
  const editing = editable && !!draft
  const dirty = editing && draft.name.trim() !== draft.original
  const publish = useEffectEvent((status: KnowledgeSpaceTitleStatus) => onStatus?.(status))

  useEffect(() => () => request.current?.abort(), [])
  useEffect(() => {publish({dirty, busy})}, [dirty, busy])
  useLayoutEffect(() => {
    if (editing || !returnFocus.current) return
    returnFocus.current = false
    trigger.current?.focus()
  }, [editing])

  const attachInput = useCallback((node: HTMLTextAreaElement | null) => {
    input.current = node
    if (!node) return
    const end = node.value.length
    node.setSelectionRange(end, end)
  }, [])

  function writeDraft(next?: Draft) {
    active.current = next
    setDraft(next)
  }

  function edit() {
    if (!editable) return
    if (active.current) {
      input.current?.focus({preventScroll:true})
      return
    }
    writeDraft({original:space.name, name:space.name})
  }

  function close(restoreFocus: boolean) {
    returnFocus.current = restoreFocus && !!input.current?.form?.contains(document.activeElement)
    composing.current = false
    saveAfterComposition.current = false
    writeDraft(undefined)
    setError(undefined)
    setConflict(undefined)
  }

  function change(text: string) {
    if (!active.current || request.current) return
    writeDraft({...active.current, name:text.replace(/\r\n?|\n/g, ' ')})
    setError(undefined)
  }

  async function save(restoreFocus: boolean, acceptConflict = false) {
    const current = active.current
    if (!current || !editable || request.current) return
    if (composing.current) {
      saveAfterComposition.current = true
      return
    }
    if (conflict && !acceptConflict) return

    const name = current.name.trim()
    const original = acceptConflict && conflict ? conflict.name : current.original
    if (name === original) {
      close(restoreFocus)
      return
    }
    if (!name || encoder.encode(name).length > 600 || /\p{Cc}/u.test(name)) {
      setError({message:name ? '空间名称过长或包含无效字符' : '请输入空间名称'})
      return
    }
    if (acceptConflict && conflict) {
      writeDraft({...current, original})
      setConflict(undefined)
    }

    const controller = new AbortController()
    const {signal} = controller
    request.current = controller
    setBusy(true)
    setError(undefined)
    let snapshot = conflict && conflict.metadataRevision > space.metadataRevision ? conflict : space
    try {
      for (let attempt = 0; attempt < 2; attempt++) {
        if (snapshot.role !== 'owner') {
          close(false)
          return
        }
        if (snapshot.name === name) {
          close(restoreFocus)
          refreshKnowledgeDirectory()
          return
        }
        if (snapshot.name !== original) {
          setConflict(snapshot)
          return
        }
        try {
          const updated = await knowledgeApi.updateSpace({
            spaceId:snapshot.id, name, description:snapshot.description, baseMetadataRevision:snapshot.metadataRevision,
          }, {signal})
          if (signal.aborted) return
          onChange(updated)
          close(restoreFocus)
          refreshKnowledgeDirectory()
          return
        } catch (reason) {
          if (signal.aborted) return
          if (attempt > 0 || ConnectError.from(reason).code !== Code.Aborted) throw reason
          snapshot = await knowledgeApi.getSpace({spaceId:space.id}, {signal})
          if (signal.aborted) return
          onChange(snapshot)
        }
      }
    } catch (reason) {
      if (!signal.aborted) setError({
        message:ConnectError.from(reason).code === Code.Aborted ? '空间仍在更新，请重试' : errorMessage(reason) || '保存失败，请重试',
        retry:true,
      })
    } finally {
      request.current = null
      if (!signal.aborted) setBusy(false)
    }
  }

  function keyDown(event: KeyboardEvent<HTMLFormElement>) {
    if (busy || composing.current || event.nativeEvent.isComposing || event.key === 'Process' || event.keyCode === 229) return
    if (event.key === 'Escape') {
      event.preventDefault()
      close(true)
    } else if (event.key === 'Enter' && event.target === input.current) {
      event.preventDefault()
      void save(true)
    }
  }

  function blur(event: FocusEvent<HTMLFormElement>) {
    if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return
    void save(false)
  }

  if (!editing) return <h1>{editable ?
    <button ref={trigger} type="button" className="wiki-metadata-title" title="编辑空间名称" onClick={edit}>{space.name}</button> :
    space.name}
  </h1>

  return <form className="wiki-metadata-form" data-field="title" aria-label="编辑空间名称" onBlur={blur} onKeyDown={keyDown} onSubmit={event => {
    event.preventDefault()
    void save(true)
  }}>
    <textarea ref={attachInput} rows={1} autoFocus readOnly={busy} aria-label="空间名称" value={draft.name}
      onChange={event => change(event.target.value)}
      onCompositionStart={() => {composing.current = true}}
      onCompositionEnd={event => {
        composing.current = false
        change(event.currentTarget.value)
        if (!saveAfterComposition.current) return
        saveAfterComposition.current = false
        void save(false)
      }} />
    {error && <div className="wiki-metadata-status">
      <p className="wiki-metadata-error" role="alert">{error.message}</p>
      {error.retry && <button type="submit" className="chip" disabled={busy}>重试</button>}
    </div>}
    {conflict && <div className="wiki-metadata-status wiki-metadata-conflict">
      <p role="alert">空间名称已更新。当前值为「{conflict.name}」。</p>
      <div className="wiki-metadata-conflict-actions">
        <button type="button" className="chip" onClick={() => close(true)}>使用当前值</button>
        <button type="button" className="chip" onClick={() => void save(true, true)}>使用我的修改</button>
      </div>
    </div>}
  </form>
}
