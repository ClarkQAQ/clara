import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import { lazy, Suspense, useRef, useState } from 'react'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { DocumentHeader } from '@clara/documents/web/document-header'
import { libraryJSON, mutation, notifyLibraryChanged, type LibraryNode } from '../library-nodes'
import { validateWikiTags } from '@clara/knowledge/web/page/knowledge-page-metadata'
import { usePwaUpdateGuard } from '../../../../web/src/app/pwa/pwa-context'
import './memory-editor.css'

const MarkdownEditor = lazy(() => import('@clara/documents/web/editor/markdown-editor'))

export function CreateMemoryDialog({parentId, close, created}: {
  parentId: string; close: () => void; created: (node: LibraryNode) => void
}) {
  const [busy,setBusy] = useState(false)
  const [toolbar,setToolbar] = useState<HTMLDivElement | null>(null)
  const [draft,setDraft] = useState({title:'',description:'',tags:[] as string[]})
  const [body,setBody] = useState<() => string>()
  const [error,setError] = useErrorMessage()
  const dirty = !!(draft.title || draft.description || draft.tags.length || body)
  const tagError = validateWikiTags(draft.tags)
  const titleInput = useRef<HTMLTextAreaElement>(null)
  usePwaUpdateGuard({dirty,busy})

  function dismiss() {
    if (!dirty || window.confirm(t('library.discardMemory'))) close()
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
      setError(reason)
    } finally {
      setBusy(false)
    }
  }

  return <Dialog title={t('library.newMemory')} className="memory-create" headerActions={<div ref={setToolbar} inert={busy} />}
    initialFocus={titleInput} close={dismiss} closeDisabled={busy}>
    <div className="memory-form">
      <DocumentHeader value={draft} titleInput={titleInput} disabled={busy} tagError={tagError}
        onChange={next => {setDraft(next);setError(undefined)}} />
      {error && <p className="wiki-metadata-error" role="alert">{error}</p>}
      <div inert={busy}>
        <Suspense fallback={<p role="status">{t('documents.openingEditor')}</p>}>
          <MarkdownEditor toolbar={toolbar} editable file={{source:'', label:t('documents.memoryBody'),
            change:(write,changed) => setBody(() => changed ? write : undefined)}} />
        </Suspense>
      </div>
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={dismiss}>{t('common.cancel')}</button>
        <button type="button" className="primary" onClick={() => void create()} disabled={busy || !draft.title.trim() || !!tagError}>
          {busy ? t('common.saving') : t('library.createMemory')}
        </button>
      </div>
    </div>
  </Dialog>
}
