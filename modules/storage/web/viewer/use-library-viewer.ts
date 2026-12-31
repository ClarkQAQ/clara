import { t } from '../../../../web/src/shared/i18n'
import { useCallback, useEffect, useRef, useState } from 'react'
import { errorMessage } from '../../../../web/src/shared/errors/errors'
import { libraryFileID } from '../library-id'
import { libraryJSON, type LibraryFileSelection, type LibraryNode } from '../library-nodes'

function fileURL(id: string) {
  const url = new URL(location.href)
  if (id) url.searchParams.set('file', id)
  else url.searchParams.delete('file')
  return url
}

function currentFileID() {
  return libraryFileID(new URLSearchParams(location.search).get('file')) || ''
}
type FileConversation = { id: string; title: string }

export function useFileConversations(id: string, referenceRevision?: bigint) {
  const [result, setResult] = useState<{id: string; refs?: FileConversation[]; failure?: unknown}>()
  useEffect(() => {
    setResult(previous => previous?.id === id ? previous : undefined)
    if (!id) return
    const controller = new AbortController()
    void libraryJSON<{ conversations: FileConversation[] }>('references', { id }, { signal: controller.signal })
      .then((value) => {
        if (!controller.signal.aborted) setResult({id, refs: value.conversations ?? []})
      })
      .catch((reason) => {
        if (controller.signal.aborted) return
        setResult(previous => ({id, refs: previous?.id === id ? previous.refs : undefined, failure: reason}))
      })
    return () => controller.abort()
  }, [id, referenceRevision])
  const current = result?.id === id ? result : undefined
  return {refs: current?.refs, refIssue: current?.failure ? errorMessage(current.failure) : ''}
}

export function useLibraryViewer() {
  const [selection, setSelection] = useState<LibraryFileSelection>(() => ({id: currentFileID()}))
  const currentSelection = useRef(selection)
  const {id} = selection
  const [node, updateNode] = useState<LibraryNode>()
  const [dirty, updateDirty] = useState(false)
  const dirtyRef = useRef(false)
  const setNode = useCallback((value: LibraryNode) => {
    updateNode(previous => currentSelection.current === selection ? value : previous)
  }, [selection])
  const setDirty = useCallback((value: boolean) => {
    if (currentSelection.current !== selection) return
    dirtyRef.current = value
    updateDirty(value)
  }, [selection])
  const confirmLeave = useCallback(() => !dirtyRef.current || window.confirm(t('library.discard')), [])
  const reset = useCallback((next: LibraryFileSelection) => {
    currentSelection.current = next
    dirtyRef.current = false
    updateNode(next.node)
    updateDirty(false)
    setSelection(next)
  }, [])
  const suspend = () => {
    if (!confirmLeave()) return false
    reset({id: ''})
    return true
  }
  const restore = () => reset({id: currentFileID()})
  const close = useCallback(() => {
    if (!confirmLeave()) return false
    history.replaceState(history.state, '', fileURL(''))
    reset({id: ''})
    return true
  }, [confirmLeave, reset])
  useEffect(() => {
    function open(e: Event) {
      const next = (e as CustomEvent<LibraryFileSelection>).detail
      if (!libraryFileID(next.id) || next.id === id || !confirmLeave()) return
      history.pushState(history.state, '', fileURL(next.id))
      reset(next)
    }
    function pop() {
      const next = currentFileID()
      if (next === id) return
      if (!confirmLeave()) {
        history.pushState(history.state, '', fileURL(id))
        return
      }
      reset({id: next})
    }
    window.addEventListener('clara:open-file', open)
    window.addEventListener('popstate', pop)
    return () => {
      window.removeEventListener('clara:open-file', open)
      window.removeEventListener('popstate', pop)
    }
  }, [id, reset, confirmLeave])
  useEffect(() => {
    if (!dirty) return
    const unload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', unload)
    return () => window.removeEventListener('beforeunload', unload)
  }, [dirty])
  const grant = node?.modifiedAt === selection.node?.modifiedAt ? selection.grant : undefined
  return { id, node, grant, setNode, dirty, setDirty, close, suspend, restore }
}
