import { parentOf, manifest, useSkillFile, type Member, type SkillFileAction } from './use-skill-file'
import { nameOf } from './asset-format'
import { SkillFileTree } from './skill-file-tree'
import { SkillFilePreview } from './skill-file-preview'
import { lazy, Suspense, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { libraryRequest } from '../../../shared/api/transfers'
import { checkHttpResponse, DisplayError, errorMessage } from '../../../shared/errors/errors'
import { DocumentHeader } from '../../documents/document-header'
import { localMarkdownPath } from '../../documents/editor/markdown-path'
import { Dialog } from '../../../shared/ui/dialog'
import { libraryJSON, mutation, notifyLibraryChanged, type LibraryNode } from '../library-nodes'

type Skill = { revision: string; files: Member[]; name: string; description: string; body: string }
type Change = { path: string; to?: string; remove?: boolean; directory?: boolean; text?: string; data?: string }
const MarkdownEditor = lazy(() => import('../../documents/editor/markdown-editor'))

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
  node,
  dirtyChanged,
  actions,
  zoomActions,
  savedSizeChanged,
  busy,
  setBusy,
}: {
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
  const [fields, setFields] = useState({ name: '', description: '', body: '' })
  const [selection, select] = useState(manifest)
  const [directory, setDirectory] = useState('')
  const [issue, setIssue] = useState('')
  const [op, setOp] = useState<SkillFileAction>()
  const [operations, setOperations] = useState<Change[]>([])
  const [reload, setReload] = useState(0)
  const writable = node.role === 'owner' || node.role === 'editor'
  const dirty =
    !!skill &&
    (operations.length > 0 ||
      files.some((f) => f.text !== undefined || f.blob) ||
      fields.name !== skill.name || fields.description !== skill.description || fields.body !== skill.body)
  useEffect(() => {
    dirtyChanged(dirty)
    return () => dirtyChanged(false)
  }, [dirty, dirtyChanged])
  function acceptSkill(data: Skill) {
    setSkill(data)
    savedSizeChanged((data.files || []).reduce((sum,file)=>sum+(file.directory?0:file.size),0))
    setFields({ name: data.name, description: data.description, body: data.body })
    setFiles((data.files || []).map((f) => ({ ...f, origin: f.path })))
    setOperations([])
    select((previous) => (data.files?.some((f) => f.path === previous) ? previous : manifest))
  }
  useEffect(() => {
    const controller = new AbortController()
    setIssue('')
    void libraryJSON<Skill>('skill', { id: node.id }, { signal: controller.signal })
      .then((data) => {
        if (controller.signal.aborted) return
        acceptSkill(data)
      })
      .catch((e) => {
        if (!controller.signal.aborted) setIssue(errorMessage(e))
      })
    return () => controller.abort()
  }, [node.id, reload])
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
      throw new DisplayError('请输入有效的文件名')
    const path = [dir, name.trim()].filter(Boolean).join('/')
    if (files.some((f) => f.path === path)) throw new DisplayError('该目录已有同名文件')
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
      setIssue(errorMessage(reason))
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
      setIssue('')
    } catch (e) {
      setIssue(errorMessage(e))
    }
  }

  function remove(path: string) {
    if (!window.confirm('删除「' + nameOf(path) + '」？')) return
    if (files.some((f) => f.path === path && f.origin)) setOperations((prev) => [...prev, { path, remove: true }])
    setFiles((prev) => prev.filter((f) => f.path !== path && !f.path.startsWith(path + '/')))
    if (selection === path || selection.startsWith(path + '/')) activate(manifest)
    setOp(undefined)
  }

  async function save() {
    if (!skill || busy) return
    setBusy(true)
    setIssue('')
    try {
      const changes: Change[] = [...operations]
      for (const file of files) {
        if (file.text !== undefined) changes.push({ path: file.path, text: file.text })
        else if (file.blob) changes.push({ path: file.path, data: await base64(file.blob) })
      }
      const response = await libraryRequest(
        'skill',
        { id: node.id },
        mutation('PUT', { revision: skill.revision, changes, ...fields })
      )
      if (response.status === 409 || response.status === 412)
        throw new DisplayError('技能已在其他位置更新。请保留草稿后重新载入。')
      acceptSkill(await checkHttpResponse(response).json())
      notifyLibraryChanged()
    } catch (e) {
      setIssue(errorMessage(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="skill-editor" inert={busy} aria-busy={busy}>
      <SkillFileTree files={files} directory={directory} selection={selection} writable={writable}
        activate={activate} setDirectory={setDirectory} setOp={setOp} addFiles={addFiles} />
      <section className="skill-content">
        {actions &&
          writable &&
          createPortal(
            <button className="primary" onClick={() => void save()} disabled={!dirty || busy}>
              {busy ? '正在保存…' : '保存更改'}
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
                  if (!dirty || window.confirm('放弃草稿并重新载入？')) setReload((n) => n + 1)
                }}
              >
                重新载入
              </button>
            </span>
          </div>
        )}
        {!skill ? (
          <p role="status">正在读取技能…</p>
        ) : selection === manifest || (/\.(?:md|markdown)$/i.test(selection) && (selected?.text !== undefined || text?.path === selection)) ? (
          <div className="md-document workspace-page">
            {selection === manifest && <DocumentHeader key={skill.revision} titleLabel="名称" readOnly={!writable} disabled={busy} showTags={false}
              value={{title:fields.name,description:fields.description,tags:[]}}
              onChange={({title,description}) => setFields(current => ({...current,name:title,description}))} />}
            <Suspense fallback={<p role="status">正在打开编辑器…</p>}>
              <MarkdownEditor key={skill.revision + ':' + selection} editable={writable} toolbar={toolbar}
                onLink={href => {
                  const path = localMarkdownPath(href,selection)?.slice(1)
                  if (!path || !files.some(file => file.path === path && !file.directory)) return false
                  activate(path)
                  return true
                }}
                file={{
                  name:selection === manifest ? undefined : nameOf(selection),
                  source:selection === manifest ? fields.body : selected?.text ?? text?.value ?? '',
                  label:selection === manifest ? '技能正文' : selection, path:selection,
                  image:async (path,signal) => {
                    const file = files.find(file => file.path === path)
                    if (file?.blob) return file.blob
                    if (!file?.origin) throw new DisplayError('找不到图片')
                    return checkHttpResponse(await libraryRequest('skill/file',{id:node.id,path:file.origin},{signal})).blob()
                  },
                  change:write => {
                    const body = write()
                    if (selection === manifest) setFields(current => ({...current,body}))
                    else changeFile(selection,body)
                  },
                }} />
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
          <p role="status">正在读取文件…</p>
        )}
      </section>
      {op && (
        <Dialog
          title={op.type === 'actions' ? nameOf(op.path) : op.type === 'rename' ? '重命名' : '新建文本文件'}
          close={() => setOp(undefined)}
        >
          {op.type === 'actions' ? (
            <>
              <button className="nav-row" onClick={() => setOp({ ...op, type: 'rename' })}>
                重命名
              </button>
              <button className="nav-row" onClick={() => remove(op.path)}>
                删除
              </button>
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
                文件名
                <input autoFocus name="name" required defaultValue={op.type === 'rename' ? nameOf(op.path) : ''} />
              </label>
              {issue && <p role="alert">{issue}</p>}
              <button className="primary">确认</button>
            </form>
          )}
        </Dialog>
      )}
    </div>
  )
}
