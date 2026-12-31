import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import { parentOf, manifest, useSkillFile, type Member, type SkillFileAction } from './use-skill-file'
import { nameOf } from './asset-format'
import { SkillFileTree } from './skill-file-tree'
import { SkillFilePreview } from './skill-file-preview'
import { lazy, Suspense, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { libraryRequest } from '../../../../web/src/shared/api/transfers'
import { checkHttpResponse, DisplayError } from '../../../../web/src/shared/errors/errors'
import { LibraryOKFEditor } from '@clara/knowledge/web/page/okf-document'
import { localMarkdownPath } from '@clara/documents/web/editor/markdown-path'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { libraryJSON, mutation, notifyLibraryChanged, type LibraryNode } from '../library-nodes'

type Skill = { revision: string; files: Member[] }
type Change = { path: string; to?: string; remove?: boolean; directory?: boolean; text?: string; data?: string }
const MarkdownEditor = lazy(() => import('@clara/documents/web/editor/markdown-editor'))

function base64(blob: Blob) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(reader.error)
    reader.onload = () => resolve(String(reader.result).split(',')[1])
    reader.readAsDataURL(blob)
  })
}

export function SkillEditor({
  toolbar,
  accountId,
  updated,
  node,
  dirtyChanged,
  actions,
  zoomActions,
  savedSizeChanged,
  busy,
  setBusy,
}: {
  accountId: string
  updated: (node: LibraryNode) => void
  toolbar: HTMLElement | null
  node: LibraryNode
  savedSizeChanged:(size:number)=>void
  busy: boolean
  setBusy: (value: boolean) => void
  actions: HTMLSpanElement | null
  zoomActions: HTMLSpanElement | null
  dirtyChanged: (dirty: boolean) => void
}) {
  const [skill, setSkill] = useState<Skill>()
  const [files, setFiles] = useState<Member[]>([])
  const [manifestDirty,setManifestDirty] = useState(false)
  const [selection, select] = useState(manifest)
  const [directory, setDirectory] = useState('')
  const [issue, setIssue] = useErrorMessage()
  const [op, setOp] = useState<SkillFileAction>()
  const [operations, setOperations] = useState<Change[]>([])
  const [reload, setReload] = useState(0)
  const writable = node.role === 'owner' || node.role === 'editor'
  const dirty =
    !!skill &&
    (operations.length > 0 ||
      files.some((f) => f.text !== undefined || f.blob))
  useEffect(() => {
    dirtyChanged(dirty || manifestDirty)
    return () => dirtyChanged(false)
  }, [dirty, manifestDirty, dirtyChanged])
  function acceptSkill(data: Skill) {
    setSkill(data)
    savedSizeChanged((data.files || []).reduce((sum,file)=>sum+(file.directory?0:file.size),0))
    setFiles((data.files || []).map((f) => ({ ...f, origin: f.path })))
    setOperations([])
    select((previous) => (data.files?.some((f) => f.path === previous) ? previous : manifest))
  }
  useEffect(() => {
    const controller = new AbortController()
    setIssue(undefined)
    void libraryJSON<Skill>('skill', { id: node.id }, { signal: controller.signal })
      .then((data) => {
        if (controller.signal.aborted) return
        acceptSkill(data)
      })
      .catch((e) => {
        if (!controller.signal.aborted) setIssue(e)
      })
    return () => controller.abort()
  }, [node.id, node.modifiedAt, reload])
  const selected = files.find((f) => f.path === selection)
  const { text, binary } = useSkillFile(node.id, skill?.revision, selection, selected, setIssue)
  function activate(path: string) {
    select(path)
    setDirectory(parentOf(path))
  }

  function changeFile(path: string, value: string) {
    setFiles((previous) => previous.map((f) => (f.path === path ? { ...f, text: f.origin && text?.path===path && text.value===value ? undefined : value } : f)))
  }

  function namedPath(name: string, dir: string) {
    if (!name.trim() || name === '.' || name === '..' || name.includes('/') || name.includes('\\'))
      throw new DisplayError(() => t('library.invalidName'))
    const path = [dir, name.trim()].filter(Boolean).join('/')
    if (path === manifest || files.some((f) => f.path === path)) throw new DisplayError(() => t('library.duplicate'))
    return path
  }

  function addFiles(incoming: File[]) {
    try {
      const added = incoming.map((blob) => ({
        path: namedPath(blob.name, directory),
        blob,
        directory: false,
        size: blob.size,
      }))
      setFiles((prev) => [...prev, ...added])
      if (added[0]) activate(added[0].path)
    } catch (reason) {
      setIssue(reason)
    }
  }

  function submitName(name: string) {
    if (!op) return
    try {
      const path = namedPath(name, op.type === 'rename' ? parentOf(op.path) : directory)
      if (op.type === 'rename') {
        const old = op.path
        setFiles((previous) =>
          previous.map((f) =>
            f.path === old || f.path.startsWith(old + '/') ? { ...f, path: path + f.path.slice(old.length) } : f
          )
        )
        if (files.some((f) => f.path === old && f.origin)) setOperations((prev) => [...prev, { path: old, to: path }])
        if (selection === old || selection.startsWith(old + '/')) activate(path + selection.slice(old.length))
      } else {
        setFiles((prev) => [...prev, { path, directory: false, size: 0, text: '' }])
        activate(path)
      }
      setOp(undefined)
      setIssue(undefined)
    } catch (e) {
      setIssue(e)
    }
  }

  function remove(path: string) {
    if (!window.confirm(t('library.confirmDelete', { name: nameOf(path) }))) return
    if (files.some((f) => f.path === path && f.origin)) setOperations((prev) => [...prev, { path, remove: true }])
    setFiles((prev) => prev.filter((f) => f.path !== path && !f.path.startsWith(path + '/')))
    if (selection === path || selection.startsWith(path + '/')) activate(manifest)
    setOp(undefined)
  }

  async function save() {
    if (!skill || busy) return
    setBusy(true)
    setIssue(undefined)
    try {
      const changes: Change[] = [...operations]
      for (const file of files) {
        if (file.text !== undefined) changes.push({ path: file.path, text: file.text })
        else if (file.blob) changes.push({ path: file.path, data: await base64(file.blob) })
      }
      const response = await libraryRequest(
        'skill',
        { id: node.id },
        mutation('PUT', { revision: skill.revision, changes })
      )
      if (response.status === 409 || response.status === 412)
        throw new DisplayError(() => t('library.skillConflict'))
      acceptSkill(await checkHttpResponse(response).json())
      notifyLibraryChanged()
    } catch (e) {
      setIssue(e)
    } finally {
      setBusy(false)
    }
  }
  function followLink(href: string) {
    const path = localMarkdownPath(href,selection)?.slice(1)
    if (!path || (path !== manifest && !files.some(file => file.path === path && !file.directory))) return false
    activate(path)
    return true
  }
  async function image(path: string,signal: AbortSignal) {
    const file = files.find(file => file.path === path)
    if (file?.blob) return file.blob
    if (!file?.origin) throw new DisplayError(() => t('library.imageMissing'))
    return checkHttpResponse(await libraryRequest('skill/file',{id:node.id,path:file.origin},{signal})).blob()
  }
  return (
    <div className="skill-editor" inert={busy} aria-busy={busy}>
      <SkillFileTree files={files} directory={directory} selection={selection} writable={writable}
        activate={activate} setDirectory={setDirectory} setOp={setOp} addFiles={addFiles} />
      <section className="skill-content">
        {actions &&
          writable && dirty &&
          createPortal(
            <button className="primary" onClick={() => void save()} disabled={!dirty || busy}>
              {busy ? t('common.saving') : t('library.saveChanges')}
            </button>,
            actions
          )}
        {issue && (
          <div className="skill-edit-status">
            <span role="alert">
              {issue}{' '}
              <button
                className="chip"
                onClick={() => {
                  if (!dirty || window.confirm(t('library.discardDraft'))) setReload((n) => n + 1)
                }}
              >{t('library.reloadDraft')}</button>
            </span>
          </div>
        )}
        {!skill ? !issue && <p role="status">{t('library.loadingSkill')}</p> :
        <div className="md-document workspace-page" hidden={selection !== manifest}>
          <LibraryOKFEditor accountId={accountId} node={node} updated={updated} actions={selection === manifest ? actions : null}
            toolbar={selection === manifest ? toolbar : null} dirtyChanged={setManifestDirty} onLink={followLink} resources={{path:manifest,image}} />
        </div>}
        {selection === manifest ? null : /\.(?:md|markdown)$/i.test(selection) && (selected?.text !== undefined || text?.path === selection) ? (
          <div className="md-document workspace-page">
            <Suspense fallback={<p role="status">{t('documents.openingEditor')}</p>}>
              <MarkdownEditor key={skill?.revision + ':' + selection} editable={writable} toolbar={toolbar}
                onLink={followLink} file={{name:nameOf(selection), path:selection, label:selection, image,
                  source:selected?.text ?? text?.value ?? '', change:write => changeFile(selection,write())}} />
            </Suspense>
          </div>
        ) : selected?.text !== undefined || text?.path === selection ? (
          <textarea
            className="skill-source"
            aria-label={selection}
            value={selected?.text ?? text?.value ?? ''}
            readOnly={!writable}
            spellCheck={false}
            onChange={(e) => changeFile(selection, e.target.value)}
          />
        ) : binary?.path === selection ? (
          <SkillFilePreview binary={binary} zoomActions={zoomActions} setIssue={setIssue} />
        ) : (
          <p role="status">{t('library.loadingFile')}</p>
        )}
      </section>
      {op && (
        <Dialog
          title={op.type === 'actions' ? nameOf(op.path) : op.type === 'rename' ? t('common.rename') : t('library.newText')}
          close={() => setOp(undefined)}
        >
          {op.type === 'actions' ? (
            <>
              <button className="nav-row" onClick={() => setOp({ ...op, type: 'rename' })}>{t('common.rename')}</button>
              <button className="nav-row" onClick={() => remove(op.path)}>{t('common.delete')}</button>
            </>
          ) : (
            <form
              className="work-form"
              onSubmit={(e) => {
                e.preventDefault()
                submitName(String(new FormData(e.currentTarget).get('name') || ''))
              }}
            >
              <label>
                {t('library.fileName')}
                <input autoFocus name="name" required defaultValue={op.type === 'rename' ? nameOf(op.path) : ''} />
              </label>
              {issue && <p role="alert">{issue}</p>}
              <button className="primary">{t('common.confirm')}</button>
            </form>
          )}
        </Dialog>
      )}
    </div>
  )
}
