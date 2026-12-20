import { lazy, Suspense, useRef, useState } from 'react'
import { Dialog } from '../../../shared/ui/dialog'
import { errorMessage } from '../../../shared/errors/errors'
import { DocumentHeader } from '../../documents/document-header'
import { libraryJSON, mutation, notifyLibraryChanged, type LibraryNode } from '../library-nodes'
import { validateWikiTags } from '../../knowledge/page/knowledge-page-metadata'
import { usePwaUpdateGuard } from '../../../app/pwa/pwa-context'
import './memory-editor.css'

const MarkdownEditor = lazy(() => import('../../documents/editor/markdown-editor'))

export function CreateMemoryDialog({parentId, close, created}: {
  parentId: string; close: () => void; created: (node: LibraryNode) => void
}) {
  const [busy,setBusy] = useState(false)
  const [toolbar,setToolbar] = useState<HTMLDivElement | null>(null)
  const [draft,setDraft] = useState({title:'',description:'',tags:[] as string[]})
  const [body,setBody] = useState<() => string>()
  const [error,setError] = useState('')
  const dirty = !!(draft.title || draft.description || draft.tags.length || body)
  const tagError = validateWikiTags(draft.tags)
  const titleInput = useRef<HTMLTextAreaElement>(null)
  usePwaUpdateGuard({dirty,busy})

  function dismiss() {
    if (!dirty || window.confirm('放弃尚未保存的记忆？')) close()
  }
  async function create() {
    if (busy || !draft.title.trim() || tagError) return
    setBusy(true)
    try {
      const {entry} = await libraryJSON<{entry:LibraryNode}>('memory/entry',{},mutation('POST',{
        ...draft, parentId, markdown:body?.() ?? '',
      }))
      notifyLibraryChanged()
      created(entry)
    } catch (reason) {
      setError(errorMessage(reason))
    } finally {
      setBusy(false)
    }
  }

  return <Dialog title="新建记忆" className="memory-create" headerActions={<div ref={setToolbar} inert={busy} />}
    initialFocus={titleInput} close={dismiss} closeDisabled={busy}>
    <div className="memory-form">
      <DocumentHeader value={draft} titleInput={titleInput} disabled={busy} tagError={tagError}
        onChange={next => {setDraft(next);setError('')}} />
      {error && <p className="wiki-metadata-error" role="alert">{error}</p>}
      <div inert={busy}>
        <Suspense fallback={<p role="status">正在打开编辑器…</p>}>
          <MarkdownEditor toolbar={toolbar} editable file={{source:'', label:'记忆正文',
            change:(write,changed) => setBody(() => changed ? write : undefined)}} />
        </Suspense>
      </div>
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={dismiss}>取消</button>
        <button type="button" className="primary" onClick={() => void create()} disabled={busy || !draft.title.trim() || !!tagError}>
          {busy ? '正在保存…' : '创建记忆'}
        </button>
      </div>
    </div>
  </Dialog>
}
