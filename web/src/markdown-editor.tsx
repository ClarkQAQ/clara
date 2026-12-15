import { useEffect, useImperativeHandle, useRef, useState, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { Copy, Image, Link2, Paperclip, Plus, Table2, Type, type LucideIcon } from 'lucide-react'
import { Editor } from '@tiptap/core'
import { Plugin, PluginKey } from 'prosemirror-state'
import { Decoration, DecorationSet, type EditorView } from 'prosemirror-view'
import { DocumentHeader } from './document-header'
import { fileMarkdownHeader } from './file-markdown-source'
import { FileMarkdownSession, type MarkdownFile } from './file-markdown-session'
import { openLibraryFilePath } from './library-nodes'
import { blockItems, execute, markdownExtensions, type InsertAction } from './markdown-blocks'
import { localMarkdownPath } from './markdown-path'
import { markdownNodeViews, type MarkdownEmbed } from './markdown-nodes'
import { EmbedDialog, embedLabels, MarkdownTools } from './markdown-tools'
import { TooltipButton } from './tooltip'
import { DisplayError } from './errors'
import { Dialog } from './dialog'
import { useErrorReporter } from './error-provider'
import { isKnowledgeAttachmentHref, knowledgeAttachmentHref, previewKnowledgeAttachment } from './knowledge-api'
import { KnowledgePicker } from './knowledge-picker'
import { knowledgePath, knowledgeRoute, type KnowledgeRoute } from './knowledge-route'
import type { KnowledgeAttachment, KnowledgePage, KnowledgePagePresence, KnowledgeSpace } from './rpc/cloud/v1/knowledge_spaces_pb'
import { SidebarMenu } from './sidebar-menu'
import { SpaceWikiSession } from './space-wiki-session'
import { WikiCollaboration, type WikiEditorMode, type WikiEditorSession, type WikiSyncStatus } from './wiki-collaboration'
import { checkWikiDocument, maxWikiMarkdownBytes, safeWikiURL, serializeWikiMarkdown, wikiSchema } from './wiki-document'
import { applySourceEdit, insertLink, markdownLink, markdownCommands, markdownEditorModes, readSourceRange, type EditorCommand } from './wiki-editor-commands'
import { findWikiSourceTable } from './wiki-source-table'
import 'prosemirror-view/style/prosemirror.css'
import 'prosemirror-tables/style/tables.css'
import './knowledge-editor-controls.css'

const colors = ['#e05b9a', '#6a75d8', '#378a74', '#c77b35', '#657bcb']
const presence = new PluginKey<DecorationSet>('wiki-presence')

export type { WikiSyncStatus } from './wiki-collaboration'

export type MarkdownEditorHandle = {
  markdown: () => Promise<string>;
  insertAttachment: (file: KnowledgeAttachment) => void;
  insertLink: (route: KnowledgeRoute, title: string) => void
}

type EditorProps = {
  editable: boolean; toolbar?: HTMLElement | null
  onLink?: (href: string) => boolean
  onStatus?: (status: WikiSyncStatus) => void
  onRevoked?: () => void
} & (
  {page: KnowledgePage; accountId: string; onAttachment: (imagesOnly: boolean) => void; space?: never; onSpaceChanged?: never; file?: never} |
  {space: KnowledgeSpace; onSpaceChanged: (space: KnowledgeSpace) => void; page?: never; accountId?: never; onAttachment?: never; file?: never} |
  {file: MarkdownFile; page?: never; accountId?: never; onAttachment?: never; space?: never; onSpaceChanged?: never}
)

type ToolGroup = 'text' | 'table' | 'insert'
type ToolMenu = {group: ToolGroup; anchor: HTMLButtonElement}
const menuLabels: Record<ToolGroup,string> = {text:'文字样式',table:'表格',insert:'插入'}

function presencePlugin() {
  return new Plugin({
    key:presence,
    state:{
      init: () => DecorationSet.empty,
      apply(transaction, previous) {
        const viewers = transaction.getMeta(presence) as KnowledgePagePresence[] | undefined
        if (!viewers) return previous.map(transaction.mapping, transaction.doc)
        const decorations: Decoration[] = []
        for (const person of viewers) {
          if (person.revision !== BigInt(getVersionFromMeta(transaction)) || person.head < 1 || person.head >= transaction.doc.content.size) continue
          const color = colors[Array.from(person.clientId).reduce((total, ch) => total + ch.charCodeAt(0), 0) % colors.length]
          decorations.push(Decoration.widget(person.head, () => {
            const mark = document.createElement('span')
            mark.className = 'wiki-remote-cursor'
            mark.style.color = color
            mark.setAttribute('aria-hidden', 'true')
            const name = document.createElement('span')
            name.textContent = person.name
            mark.append(name)
            return mark
          }, {key:person.clientId,side:1}))
        }
        return DecorationSet.create(transaction.doc, decorations)
      },
    },
    props:{decorations: state => presence.getState(state)},
  })
}

function getVersionFromMeta(transaction: {getMeta: (key: string) => unknown}) {
  return transaction.getMeta('wiki-presence-revision') as number
}

export default function MarkdownEditor(props: EditorProps & {
  ref?: Ref<MarkdownEditorHandle>
}) {
  const {ref,file,page,space,accountId,editable,onAttachment,toolbar} = props
  const spaceId = page?.spaceId ?? space?.id ?? ''
  const pageId = page?.id
  const markdown = page?.markdown ?? space?.markdown ?? file?.source ?? ''
  const [header,setHeader] = useState(() => file?.name ? fileMarkdownHeader(file.source) : undefined)
  const editor = useRef<HTMLDivElement>(null)
  const sourceInput = useRef<HTMLTextAreaElement>(null)
  const view = useRef<EditorView>(null)
  const session = useRef<WikiEditorSession>(null)
  const report = useErrorReporter()
  const [tools, setTools] = useState<ToolMenu>()
  const [link, setLink] = useState<'link' | 'image'>()
  const [embed,setEmbed] = useState<MarkdownEmbed>()
  const [instance,setInstance] = useState<{editor:Editor; handle:HTMLElement}>()
  const [reference, setReference] = useState<HTMLElement>()
  const referencePicked = useRef(false)
  const [recovery, setRecovery] = useState(false)
  const [mode, setMode] = useState<WikiEditorMode>('render')
  const [switching, setSwitching] = useState(false)
  const [status, setStatus] = useState<WikiSyncStatus>()
  const rendered = mode === 'render'
  const visualEditing = editable && !status?.previewOnly
  const renderEditable = visualEditing && rendered && !switching
  const options = useRef(props)
  options.current = props

  function insert(action: InsertAction) {
    if (action === 'link' || action === 'image') setLink(action)
    else if (action === 'reference') {
      referencePicked.current = false
      setReference(view.current?.dom)
    } else if (action === 'upload' || action === 'attachment') options.current.onAttachment?.(action === 'upload')
    else setEmbed({type:action})
  }

  useEffect(() => {
    const mount = editor.current
    if (!mount) return
    function publish(status: WikiSyncStatus) {
      const current = view.current
      if (page && current) {
        current.updateState(current.state.apply(current.state.tr
          .setMeta('wiki-presence-revision', Number(status.revision)).setMeta(presence,status.viewers)))
      }
      setStatus(status)
      if (status.mode) setMode(status.mode)
      options.current.onStatus?.(status)
    }
    const handle = document.createElement('div')
    handle.className = 'md-block-handle'
    handle.style.visibility = 'hidden'
    const validation = new Plugin({
      filterTransaction(tr) {
        if (!tr.docChanged) return true
        try {
          if (file) checkWikiDocument(tr.doc)
          else if (new TextEncoder().encode(serializeWikiMarkdown(tr.doc)).length > maxWikiMarkdownBytes) throw new Error('Page exceeds the Markdown size limit')
          return true
        } catch {
          report(new DisplayError('编辑内容超出页面支持范围，原内容已保留'))
          return false
        }
      },
    })
    const tiptap = new Editor({
      element:mount, schemaSpec:wikiSchema.spec, injectCSS:false, editable,
      content:{type:'doc',content:[{type:'paragraph'}]},
      extensions:markdownExtensions(handle, mount.closest('dialog') ?? document.body,
        current => blockItems(current,insert,!file,!!onAttachment), page ? [validation,presencePlugin()] : [validation]),
      onTransaction({transaction}) {
        if (transaction.docChanged || (page && transaction.selectionSet)) session.current?.changed()
      },
      editorProps:{
        attributes:{class:'wiki-prose',role:'textbox','aria-label':file?.label ?? (file ? '文件正文' : page ? '页面正文' : '空间正文'),
          'aria-multiline':'true',tabindex:'0'},
        handleKeyDown(view, event) {
          if (event.isComposing || view.composing || event.key === 'Process' || !view.editable) return false
          if (event.key === 'k' && (event.metaKey || event.ctrlKey)) {
            event.stopPropagation()
            setLink('link')
            return true
          }
          return false
        },
        handleClick(view, _pos, event) {
          const target = event.target instanceof Element ? event.target.closest('a') : null
          const href = target?.getAttribute('href')
          if (!href || (!event.metaKey && !event.ctrlKey && view.editable)) return false
          if (isKnowledgeAttachmentHref(href)) {
            void previewKnowledgeAttachment(href).catch(report)
            return true
          }
          event.preventDefault()
          if (options.current.onLink?.(href)) return true
          const path = localMarkdownPath(href,file?.path)
          if (path && !knowledgeRoute(href) && (file?.path || path.startsWith('/mnt/files/'))) void openLibraryFilePath(path).catch(report)
          else if (safeWikiURL(href)) window.open(href,'_blank','noopener,noreferrer')
          return true
        },
      },
    })
    const current = tiptap.view
    const {schema, plugins} = current.state
    const revoked = () => options.current.onRevoked?.()
    const synchronizer: WikiEditorSession = page
      ? new WikiCollaboration(accountId,{spaceId,pageId:page.id},schema,plugins,publish,revoked)
      : space ? new SpaceWikiSession(space,schema,plugins,publish,updated => options.current.onSpaceChanged?.(updated),revoked)
      : new FileMarkdownSession(schema,plugins,publish,(write,dirty) => options.current.file?.change(write,dirty))
    const snapshot = page ?? {revision:space?.metadataRevision ?? 0n,markdown}
    session.current = synchronizer
    view.current = current
    current.setProps({nodeViews:markdownNodeViews(setEmbed,report,file)})
    current.updateState(synchronizer.state(snapshot))
    synchronizer.connect(current,snapshot,'render')
    setInstance({editor:tiptap,handle})
    return () => {
      synchronizer.close()
      tiptap.destroy()
      view.current = null
      session.current = null
    }
  }, [accountId,pageId,spaceId,report])

  useEffect(() => {
    if (!instance || instance.editor.isDestroyed) return
    if (instance.editor.isEditable !== visualEditing) {
      instance.editor.setEditable(visualEditing,false)
      instance.editor.view.setProps({nodeViews:markdownNodeViews(setEmbed,report,options.current.file)})
    }
    instance.editor.view.dom.setAttribute('aria-readonly',String(!visualEditing))
  }, [instance,visualEditing,report])
  useEffect(() => {
    if (space && session.current instanceof SpaceWikiSession) session.current.observeSpace(space)
  }, [space])

  useImperativeHandle(ref, () => ({
    markdown: () => session.current?.markdown() ?? Promise.resolve(markdown),
    insertAttachment(file) {
      if (!editable || !pageId) return
      const href = knowledgeAttachmentHref({spaceId,pageId},file.id)
      const image = /^image\/(png|jpeg|webp|gif|avif)$/.test(file.contentType)
      const current = view.current
      if (!rendered) insertSourceLink(href,file.name,image)
      else if (current && image) {
        current.dispatch(current.state.tr.replaceSelectionWith(current.state.schema.nodes.image.create({src:href,alt:file.name})).scrollIntoView())
        current.focus()
      } else if (current) insertLink(current,href,file.name)
    },
    insertLink(route,title) {
      if (editable) addLink(knowledgePath(route),title)
    },
  }))

  function insertSourceLink(href: string, title: string, image = false) {
    const field = sourceInput.current
    if (!field) return
    const {value,from,to} = readSourceRange(field)
    applySourceEdit(field,{from,to,text:markdownLink(href,title || value.slice(from,to) || href,image)},editSource)
  }

  function addLink(href: string, title: string) {
    if (!rendered) insertSourceLink(href,title)
    else if (view.current) insertLink(view.current,href,title)
  }

  function editSource(value: string) {
    session.current?.editSource(value)
    if (file?.name) setHeader(fileMarkdownHeader(value))
  }

  function openReference() {
    if (!tools || switching) return
    referencePicked.current = false
    setReference(tools.anchor)
  }

  function closeReference() {
    const picked = referencePicked.current
    setReference(undefined)
    window.requestAnimationFrame(() => {
      if (!picked && reference?.isConnected) reference.focus({preventScroll:true})
      else if (rendered) view.current?.focus()
      else sourceInput.current?.focus({preventScroll:true})
    })
  }

  function itemsFor(commands: EditorCommand[], inTableMenu = false) {
    const field = sourceInput.current
    const range = !rendered && field ? readSourceRange(field) : undefined
    const table = inTableMenu && range ? findWikiSourceTable(range) : undefined
    return commands.map(({label,icon:Icon,command,source}) => ({
      id:label, label, icon:<Icon aria-hidden="true" />,
      disabled:rendered ? !view.current || !command(view.current.state) : !range || (typeof source === 'function' && !source(range,table)),
      action:() => {
        if (rendered && view.current) {
          execute(view.current,command)
          return
        }
        const current = sourceInput.current
        if (!editable || switching || !current) return
        if (typeof source === 'string') {
          current.focus({preventScroll:true})
          document.execCommand(source)
          return
        }
        const selection = readSourceRange(current)
        const edit = source(selection,inTableMenu ? findWikiSourceTable(selection) : undefined)
        if (edit) applySourceEdit(current,edit,editSource)
      },
    }))
  }

  function copyMarkdown() {
    void (session.current?.markdown() ?? Promise.resolve(markdown))
      .then(text => navigator.clipboard.writeText(text)).catch(report)
  }

  const insertionItems = [
    ...(!file ? [{id:'reference',label:'引用页面或空间',icon:<Link2 aria-hidden="true" />,action:openReference}] : []),
    ...(onAttachment ? [{id:'image',label:'图片链接',icon:<Image aria-hidden="true" />,action:() => insert('image')}] : []),
    {id:'link',label:'插入链接',icon:<Link2 aria-hidden="true" />,action:() => setLink('link')},
    ...(onAttachment ? [{id:'upload',label:'上传附件',icon:<Paperclip aria-hidden="true" />,action:() => onAttachment(false)}] : []),
  ]
  function menuItems(group: ToolGroup) {
    const {textCommands,tableCommands,blockCommands} = markdownCommands(view.current?.state.schema ?? wikiSchema)
    if (group === 'text') return itemsFor(textCommands)
    if (group === 'table') return itemsFor(tableCommands,true)
    const embeds = rendered ? (['math_inline','math_block','mermaid','footnote'] as const).map(type =>
      ({id:type,label:embedLabels[type],action:() => insert(type)})) : []
    return [...insertionItems,...embeds,...itemsFor(blockCommands),
      {id:'copy',label:'复制 Markdown',icon:<Copy aria-hidden="true" />,action:copyMarkdown}]
  }

  async function chooseMode(next: WikiEditorMode) {
    const current = session.current
    if (!current || switching) return false
    if (next === mode) return true
    setTools(undefined)
    setSwitching(true)
    try {
      if (!(await current.switchMode(next)) || session.current !== current) return false
      setMode(next)
      requestAnimationFrame(() => {
        if (next === 'source') sourceInput.current?.focus({preventScroll:true})
        else view.current?.focus()
      })
      return true
    } catch (reason) {
      if (session.current === current) report(reason)
      return false
    } finally {
      if (session.current === current) setSwitching(false)
    }
  }
  function menuButton(group: ToolGroup, Icon: LucideIcon) {
    return <TooltipButton label={menuLabels[group]} aria-haspopup="menu"
      aria-expanded={tools?.group === group} disabled={switching} onMouseDown={event => event.preventDefault()} onClick={event => {
        setTools(tools?.group === group ? undefined : {group,anchor:event.currentTarget})
      }}><Icon aria-hidden="true" /></TooltipButton>
  }

  const draft = status?.draft
  const source = status?.source
  const conflict = status?.conflict ?? source?.conflict
  return <>
    {file?.name && <DocumentHeader readOnly value={{
      title:header?.title || file.name, description:header?.description ?? '', tags:header?.tags ?? [],
    }} />}
    {instance && renderEditable && <MarkdownTools {...instance} wiki={!file} uploads={!!onAttachment} insert={insert} />}
    {instance && embed && renderEditable && <EmbedDialog editor={instance.editor} embed={embed} close={() => setEmbed(undefined)} />}
    {toolbar && createPortal(<div className="wiki-editor-toolbar">
      <div className="wiki-editor-modes" role="group" aria-label="正文模式" aria-busy={switching}>
        {markdownEditorModes.map(([value,label]) => <button key={value} type="button" aria-pressed={mode === value}
          aria-disabled={switching} onClick={() => void chooseMode(value)}>{label}</button>)}
      </div>
      <div className="wiki-editor-tools" role="group" aria-label="正文排版">
        {editable && (!rendered || !status?.previewOnly) ? <>
          {menuButton('text',Type)}
          <TooltipButton label="插入图片" disabled={switching} onMouseDown={event => event.preventDefault()}
            onClick={() => insert(onAttachment ? 'upload' : 'image')}><Image aria-hidden="true" /></TooltipButton>
          {menuButton('table',Table2)}
          {menuButton('insert',Plus)}
        </> : <TooltipButton label="复制 Markdown" onClick={copyMarkdown}><Copy aria-hidden="true" /></TooltipButton>}
      </div>
    </div>,toolbar)}
    {rendered && status?.previewOnly && editable && <p role="status" className="subtle">此文档包含特殊语法，请切换到原文编辑。</p>}
    {editable && tools && <SidebarMenu portal={tools.anchor.closest('dialog') ?? document.body} anchor={tools.anchor} label={menuLabels[tools.group]} close={() => setTools(undefined)} compact
      items={menuItems(tools.group).map(item => ({...item,
        action:() => {setTools(undefined);item.action()}}))} />}
    {draft !== undefined && <div className="wiki-state wiki-editor-notice">
      <p role="status">服务器恢复了页面版本，先前的本地编辑已保留。</p>
      <button type="button" className="chip" onClick={() => setRecovery(true)}>查看本地草稿</button>
    </div>}
    {status?.error && status.dirty && editable && !conflict && <div className="wiki-editor-notice">
      <button type="button" className="chip" onClick={() => session.current?.retry?.()}>重试保存</button>
    </div>}
    {conflict && <div className="wiki-editor-notice">
      <p role="alert">服务器上有更新。你可以采用最新原文，或核对后保存下方的草稿。</p>
      <details><summary>查看服务器原文</summary><pre>{conflict.markdown}</pre></details>
      <div className="wiki-editor-notice-actions">
        <button type="button" className="chip" disabled={!editable} onClick={() => session.current?.resolveConflict?.(true)}>采用服务器原文</button>
        <button type="button" className="chip" disabled={!editable} onClick={() => session.current?.resolveConflict?.(false)}>保存当前草稿</button>
      </div>
    </div>}
    <div className="wiki-editor-mount" data-editable={visualEditing} ref={editor} hidden={!rendered} />
    {!rendered && <div className="wiki-editor-mount wiki-source-editor">
      <textarea ref={sourceInput} className="wiki-prose wiki-source-input" aria-label="Markdown 正文"
        value={source?.markdown ?? markdown} readOnly={!editable || switching} spellCheck={false} autoCapitalize="off"
        placeholder={editable ? '输入 Markdown…' : undefined}
        onChange={event => editSource(event.target.value)}
        onCompositionStart={() => session.current?.composeSource?.(true)}
        onCompositionEnd={() => session.current?.composeSource?.(false)}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing || event.key === 'Process' || !editable || switching) return
          if (event.key === 'k' && (event.metaKey || event.ctrlKey)) {
            event.preventDefault()
            event.stopPropagation()
            setLink('link')
          }
        }} />
    </div>}
    {editable && reference && <KnowledgePicker title="引用页面或空间" pick={item => {
      referencePicked.current = true
      addLink(knowledgePath(item),item.title)
    }} close={closeReference} />}
    {link && <Dialog title={link === 'image' ? '图片链接' : '插入链接'} close={() => setLink(undefined)}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const values = new FormData(event.currentTarget)
        const href = String(values.get('href')).trim()
        if (!safeWikiURL(href)) return report(new DisplayError('链接地址无效'))
        const title = String(values.get('title') || '')
        const current = view.current
        if (link === 'link') addLink(href,title)
        else if (!rendered) insertSourceLink(href,title,true)
        else if (current) {
          current.dispatch(current.state.tr.replaceSelectionWith(current.state.schema.nodes.image.create({src:href,alt:title})))
          current.focus()
        }
        setLink(undefined)
      }}><label>链接地址<input name="href" autoFocus required /></label><label>{link === 'image' ? '替代文字' : '显示文字'}<input name="title" /></label>
        <div className="dialog-actions"><button className="primary">插入</button></div>
      </form>
    </Dialog>}
    {recovery && draft !== undefined && <Dialog title="本地正文草稿" close={() => setRecovery(false)} className="wiki-source-dialog">
      <label className="work-form">Markdown 草稿<textarea rows={12} value={draft} readOnly /></label>
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={() => {
          session.current?.clearDraft?.()
          setRecovery(false)
        }}>舍弃草稿</button>
        <button type="button" className="chip" onClick={() => void navigator.clipboard.writeText(draft).catch(report)}>复制 Markdown</button>
        {editable && <button type="button" className="primary" disabled={switching} onClick={() => void chooseMode('source').then(changed => {
          if (!changed) return
          session.current?.changeSource?.(draft)
          session.current?.clearDraft?.()
          setRecovery(false)
        })}>应用草稿</button>}
      </div>
    </Dialog>}
  </>
}
