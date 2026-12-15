import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown, ChevronRight, File as FileIcon, FilePlus, Folder, MoreHorizontal, Upload } from 'lucide-react'
import { libraryRequest } from './api'
import { checkHttpResponse, DisplayError, errorMessage } from './errors'
import { DocumentHeader } from './document-header'
import { localMarkdownPath } from './markdown-path'
import { Dialog } from './dialog'
import { filePreviewKind, mediaPreviewHint } from './file-preview-types'
import { ImageCanvas } from './image-canvas'
import { FileMediaContent } from './file-media'
import { libraryJSON, mutation, notifyLibraryChanged, type LibraryNode } from './library-nodes'

type Member = { path: string; directory: boolean; size: number; origin?: string; blob?: Blob; text?: string }
type Skill = { revision: string; files: Member[]; name: string; description: string; body: string }
type Change = { path: string; to?: string; remove?: boolean; directory?: boolean; text?: string; data?: string }
const MarkdownEditor = lazy(() => import('./markdown-editor'))
const FileFormatContent = lazy(() => import('./file-format-content'))
const manifest = 'SKILL.md'
const parentOf = (path: string) => path.split('/').slice(0, -1).join('/')
const baseName = (path: string) => path.split('/').at(-1) || path
const textName = (path: string) =>
  /(?:^|\/)(?:LICENSE|README|Makefile|Dockerfile)$|\.(?:md|markdown|txt|yaml|yml|json|toml|xml|html?|css|svg|py|go|js|ts|tsx|jsx|sh|sql|csv|ini|cfg|log|env)$/i.test(
    path
  )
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
  const [folded, setFolded] = useState<string[]>([])
  const [text, setText] = useState<{ path: string; value: string }>()
  const [binary, setBinary] = useState<{ path: string; url: string; blob: Blob; data?: ArrayBuffer }>()
  const [issue, setIssue] = useState('')
  const [op, setOp] = useState<{ type: 'create' | 'rename' | 'actions'; path: string }>()
  const [operations, setOperations] = useState<Change[]>([])
  const [reload, setReload] = useState(0)
  const upload = useRef<HTMLInputElement>(null)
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
  const origin = selected?.origin
  const blob = selected?.blob
  useEffect(() => {
    const controller = new AbortController()
    setText(undefined)
    setBinary(undefined)
    let url: string | undefined
    if (selection !== manifest && selected && !selected.directory) {
      void (async () => {
        const data =
          blob ||
          (origin
            ? await checkHttpResponse(
                await libraryRequest('skill/file', { id: node.id, path: origin }, { signal: controller.signal })
              ).blob()
            : new Blob([''], { type: 'text/plain' }))
        if (controller.signal.aborted) return
        if (textName(selection) || data.type.startsWith('text/') || (!origin && !blob)) {
          const value = new TextDecoder('utf-8', {ignoreBOM:true}).decode(await data.arrayBuffer())
          if (!controller.signal.aborted) setText({ path: selection, value })
        } else {
          const kind = filePreviewKind(data.type)
          const bytes = kind && ['docx', 'xlsx', 'pptx', 'pdf'].includes(kind) ? await data.arrayBuffer() : undefined
          if (controller.signal.aborted) return
          url = URL.createObjectURL(data)
          setBinary({ path: selection, url, blob: data, data: bytes })
        }
      })().catch((e) => {
        if (!controller.signal.aborted) setIssue(errorMessage(e))
      })
    }
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [node.id, selection, origin, blob, skill?.revision, !!selected])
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
    if (!window.confirm('删除「' + baseName(path) + '」？')) return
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
  function tree(dir: string): React.ReactNode {
    const children = files
      .filter((f) => parentOf(f.path) === dir)
      .sort((a, b) =>
        a.path === manifest
          ? -1
          : b.path === manifest
            ? 1
            : Number(b.directory) - Number(a.directory) || a.path.localeCompare(b.path)
      )
    return children.map((f) => (
      <li key={f.path}>
        <div className="skill-file-row" data-active={(f.directory ? directory : selection) === f.path}>
          <button
            onClick={() => {
              if (f.directory) {
                setDirectory(f.path)
                setFolded((prev) => (prev.includes(f.path) ? prev.filter((p) => p !== f.path) : [...prev, f.path]))
              } else activate(f.path)
            }}
          >
            {f.directory ? (
              <>
                {folded.includes(f.path) ? <ChevronRight /> : <ChevronDown />}
                <Folder />
              </>
            ) : (
              <FileIcon />
            )}
            {baseName(f.path)}
          </button>
          {writable && f.path !== manifest && (
            <button
              className="icon"
              aria-label={f.path + ' 的操作'}
              onClick={() => setOp({ type: 'actions', path: f.path })}
            >
              <MoreHorizontal />
            </button>
          )}
        </div>
        {f.directory && !folded.includes(f.path) && <ul>{tree(f.path)}</ul>}
      </li>
    ))
  }
  const media = binary && (mediaPreviewHint(selection, binary.blob.type) || filePreviewKind(binary.blob.type))
  return (
    <div className="skill-editor" inert={busy} aria-busy={busy}>
      <aside>
        <header>
          <button className="plain" onClick={() => setDirectory('')}>
            文件
          </button>
          <div>
            {writable && (
              <>
                <button
                  className="chip skill-tree-action"
                  aria-label="新建文本文件"
                  title="新建文本文件"
                  onClick={() => setOp({ type: 'create', path: '' })}
                >
                  <FilePlus />
                  <span>新建</span>
                </button>
                <button className="chip skill-tree-action" aria-label="上传文件" onClick={() => upload.current?.click()}>
                  <Upload />
                  <span>上传</span>
                </button>
              </>
            )}
            <input
              type="file"
              hidden
              multiple
              ref={upload}
              onChange={(e) => {
                try {
                  const added = Array.from(e.target.files || []).map((blob) => ({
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
                e.target.value = ''
              }}
            />
          </div>
        </header>
        <ul>{tree('')}</ul>
      </aside>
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
            {issue && (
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
            )}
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
                  name:selection === manifest ? undefined : baseName(selection),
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
          media === 'image' ? (
            <ImageCanvas key={binary.url} src={binary.url} name={selection} actions={zoomActions}
              onError={() => setIssue('无法预览图片')} />
          ) : media === 'audio' || media === 'video' ? (
            <FileMediaContent
              kind={media}
              name={selection}
              source={{ url: binary.url, size: binary.blob.size }}
              onError={() => setIssue('无法预览此媒体')}
            />
          ) : binary.data && media ? (
            <Suspense fallback={<p role="status">正在打开文件…</p>}>
              <FileFormatContent kind={media} name={selection} data={binary.data} editable={false} onDraft={() => {}} />
            </Suspense>
          ) : (
            <div className="node-empty">
              <FileIcon />
              <p>无法预览</p>
              <a href={binary.url} download={baseName(selection)}>
                下载文件
              </a>
            </div>
          )
        ) : (
          <p role="status">正在读取文件…</p>
        )}
      </section>
      {op && (
        <Dialog
          title={op.type === 'actions' ? baseName(op.path) : op.type === 'rename' ? '重命名' : '新建文本文件'}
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
                <input autoFocus name="name" required defaultValue={op.type === 'rename' ? baseName(op.path) : ''} />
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
