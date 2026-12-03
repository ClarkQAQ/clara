import { useEffect, useImperativeHandle, useRef, useState, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { Bold, Code as CodeIcon, Copy, Heading2, Image, Italic, Link2, List, ListChecks, ListOrdered, Minus, Paperclip, Plus, Quote, Redo2, Table2, Type, Undo2, type LucideIcon } from 'lucide-react'
import { baseKeymap, setBlockType, toggleMark, wrapIn } from 'prosemirror-commands'
import { history, redo, undo } from 'prosemirror-history'
import { inputRules, textblockTypeInputRule, wrappingInputRule } from 'prosemirror-inputrules'
import { keymap } from 'prosemirror-keymap'
import type { Node } from 'prosemirror-model'
import { liftListItem, sinkListItem, splitListItem, wrapInList } from 'prosemirror-schema-list'
import { Plugin, PluginKey, type Command } from 'prosemirror-state'
import { addColumnAfter, addRowAfter, deleteColumn, deleteRow, deleteTable, tableEditing } from 'prosemirror-tables'
import { Decoration, DecorationSet, EditorView, type NodeView } from 'prosemirror-view'
import { DisplayError } from './errors'
import { Dialog } from './dialog'
import { useErrorReporter } from './error-provider'
import { downloadKnowledgeAttachment, isKnowledgeAttachmentHref, knowledgeAttachmentHref, readKnowledgeAttachment } from './knowledge-api'
import { KnowledgePicker } from './knowledge-picker'
import { knowledgePath, type KnowledgeRoute } from './knowledge-route'
import type { KnowledgeAttachment, KnowledgePage, KnowledgePagePresence, KnowledgeSpace } from './rpc/cloud/v1/knowledge_spaces_pb'
import { SidebarMenu } from './sidebar-menu'
import { SpaceWikiSession } from './space-wiki-session'
import { WikiCollaboration, type WikiEditorMode, type WikiEditorSession, type WikiSyncStatus } from './wiki-collaboration'
import { checkWikiDocument, maxWikiMarkdownBytes, safeWikiURL, serializeWikiMarkdown, wikiSchema } from './wiki-document'
import { formatWikiSource, insertWikiSourceBlock, type SourceEdit, type SourceFormatCommand, type SourceRange } from './wiki-source-format'
import { findWikiSourceTable, type SourceTableCommand } from './wiki-source-table'
import 'prosemirror-view/style/prosemirror.css'
import 'prosemirror-tables/style/tables.css'
import './knowledge-editor-controls.css'

const {nodes, marks} = wikiSchema
const colors = ['#e05b9a', '#6a75d8', '#378a74', '#c77b35', '#657bcb']
const presence = new PluginKey<DecorationSet>('wiki-presence')

export type { WikiSyncStatus } from './wiki-collaboration'

export type KnowledgeEditorHandle = {
  markdown: () => Promise<string>;
  insertAttachment: (file: KnowledgeAttachment) => void;
  insertLink: (route: KnowledgeRoute, title: string) => void
}

type EditorProps = {
  editable: boolean; onStatus: (status: WikiSyncStatus) => void; onRevoked: () => void;
  onLink: (href: string) => boolean; toolbar?: HTMLElement | null
} & (
  {page: KnowledgePage; accountId: string; onAttachment: (imagesOnly: boolean) => void; space?: never; onSpaceChanged?: never} |
  {space: KnowledgeSpace; onSpaceChanged: (space: KnowledgeSpace) => void; page?: never; accountId?: never; onAttachment?: never}
)

type SourceTable = ReturnType<typeof findWikiSourceTable>
type SourceEditCommand = (range: SourceRange, table: SourceTable) => SourceEdit | undefined
type EditorCommand = {label: string; icon: LucideIcon; command: Command; source: SourceEditCommand | 'undo' | 'redo'}
type ToolGroup = 'text' | 'table' | 'insert'
type ToolMenu = {group: ToolGroup; anchor: HTMLButtonElement}
const menuLabels: Record<ToolGroup,string> = {text:'文字样式',table:'表格',insert:'插入'}
const modeStorageKey = 'clara:wiki-editor-mode'
const editorModes = [['render','渲染'],['source','原文']] as const

function preferredMode(): WikiEditorMode {
  try {
    if (localStorage.getItem(modeStorageKey) === 'source') return 'source'
  } catch {
    // The editor also works when browser storage is disabled.
  }
  return 'render'
}

function markdownLink(href: string, title: string, image: boolean) {
  const label = title.replace(/[-\\[\]*_~<>`]/g, '\\$&').replace(/[\r\n]+/g, ' ')
  const destination = href.replaceAll('<','%3C').replaceAll('>','%3E')
  return (image ? '!' : '') + '[' + label + '](<' + destination + '>)'
}

function readSourceRange(field: HTMLTextAreaElement): SourceRange {
  return {value:field.value, from:field.selectionStart, to:field.selectionEnd}
}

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

function table() {
  const rows = Array.from({length:2}, (_, row) => nodes.table_row.create(null,
    Array.from({length:3}, () => (row ? nodes.table_cell : nodes.table_header).createAndFill()!)))
  return nodes.table.create(null, rows)
}

function insertBlock(content: () => Node): Command {
  return (state, dispatch) => {
    dispatch?.(state.tr.replaceSelectionWith(content()).scrollIntoView())
    return true
  }
}

const task: Command = (state, dispatch) => {
  const {$from} = state.selection
  for (let depth = $from.depth; depth > 0; depth--) {
    const item = $from.node(depth)
    if (item.type === nodes.list_item) {
      dispatch?.(state.tr.setNodeMarkup($from.before(depth), undefined, {...item.attrs,checked:item.attrs.checked === null ? false : !item.attrs.checked}))
      return true
    }
  }
  return wrapInList(nodes.bullet_list)(state, dispatch && (transaction => {
    const {$from} = transaction.selection
    for (let depth = $from.depth; depth > 0; depth--) {
      const item = $from.node(depth)
      if (item.type === nodes.list_item) {
        transaction.setNodeMarkup($from.before(depth),undefined,{...item.attrs,checked:false})
        break
      }
    }
    dispatch(transaction)
  }))
}

function sourceFormat(command: SourceFormatCommand): SourceEditCommand {
  return range => formatWikiSource(range,command)
}

function sourceTableEdit(command: SourceTableCommand): SourceEditCommand {
  return (_range, current) => current?.edit(command)
}

const textCommands: EditorCommand[] = [
  {label:'粗体',icon:Bold,command:toggleMark(marks.strong),source:sourceFormat('bold')},
  {label:'斜体',icon:Italic,command:toggleMark(marks.em),source:sourceFormat('italic')},
  {label:'小标题',icon:Heading2,command:setBlockType(nodes.heading,{level:2}),source:sourceFormat('heading')},
  {label:'普通段落',icon:Type,command:setBlockType(nodes.paragraph),source:sourceFormat('paragraph')},
  {label:'无序列表',icon:List,command:wrapInList(nodes.bullet_list),source:sourceFormat('bullet')},
  {label:'有序列表',icon:ListOrdered,command:wrapInList(nodes.ordered_list),source:sourceFormat('ordered')},
  {label:'任务清单',icon:ListChecks,command:task,source:sourceFormat('task')},
  {label:'引用',icon:Quote,command:wrapIn(nodes.blockquote),source:sourceFormat('quote')},
  {label:'代码块',icon:CodeIcon,command:setBlockType(nodes.code_block),source:sourceFormat('code')},
]
const tableCommands: EditorCommand[] = [
  {label:'插入表格',icon:Table2,command:insertBlock(table),
    source:range => insertWikiSourceBlock(range,serializeWikiMarkdown(wikiSchema.node('doc',null,table())))},
  {label:'添加表格行',icon:Plus,command:addRowAfter,source:sourceTableEdit('add-row')},
  {label:'添加表格列',icon:Plus,command:addColumnAfter,source:sourceTableEdit('add-column')},
  {label:'删除表格行',icon:Minus,command:deleteRow,source:sourceTableEdit('delete-row')},
  {label:'删除表格列',icon:Minus,command:deleteColumn,source:sourceTableEdit('delete-column')},
  {label:'删除表格',icon:Minus,command:deleteTable,source:sourceTableEdit('delete-table')},
]
const blockCommands: EditorCommand[] = [
  {label:'分隔线',icon:Minus,command:insertBlock(() => nodes.horizontal_rule.create()),source:sourceFormat('divider')},
  {label:'撤销',icon:Undo2,command:undo,source:'undo'},
  {label:'重做',icon:Redo2,command:redo,source:'redo'},
]

function taskNodeView(initial: Node, view: EditorView, getPos: () => number | undefined): NodeView {
  const dom = document.createElement('li')
  const contentDOM = document.createElement('div')
  const checkbox = document.createElement('input')
  checkbox.type = 'checkbox'
  checkbox.setAttribute('aria-label','完成任务')
  checkbox.contentEditable = 'false'
  checkbox.addEventListener('change', () => {
    const position = getPos()
    const item = position === undefined ? null : view.state.doc.nodeAt(position)
    if (item && view.editable) view.dispatch(view.state.tr.setNodeMarkup(position!, undefined, {...item.attrs,checked:checkbox.checked}))
  })
  dom.append(contentDOM)
  function update(node: Node) {
    const checked = node.attrs.checked as boolean | null
    if (checked === null) {
      checkbox.remove()
      delete dom.dataset.task
    } else {
      dom.dataset.task = String(checked)
      dom.prepend(checkbox)
      checkbox.checked = checked
      checkbox.disabled = !view.editable
    }
    return true
  }
  update(initial)
  return {dom,contentDOM,update,stopEvent:event => event.target === checkbox,ignoreMutation:mutation => mutation.target === checkbox}
}

function imageNodeView(initial: Node): NodeView {
  const dom = document.createElement('img')
  dom.referrerPolicy = 'no-referrer'
  dom.loading = 'lazy'
  dom.decoding = 'async'
  let current = ''
  let blobURL = ''
  let request: AbortController | undefined
  function clear() {
    request?.abort()
    if (blobURL) URL.revokeObjectURL(blobURL)
    blobURL = ''
  }
  function update(node: Node) {
    dom.alt = node.attrs.alt || ''
    dom.title = node.attrs.title || ''
    const href = String(node.attrs.src)
    if (href === current) return true
    current = href
    clear()
    dom.removeAttribute('src')
    if (isKnowledgeAttachmentHref(href)) {
      const controller = new AbortController()
      request = controller
      void readKnowledgeAttachment(href, controller.signal, true).then(blob => {
        if (!controller.signal.aborted && /^image\/(png|jpeg|webp|gif|avif)$/.test(blob.type)) {
          blobURL = URL.createObjectURL(blob)
          dom.src = blobURL
        }
      }).catch(() => {if (!controller.signal.aborted) dom.alt ||= '无法读取图片'})
    } else if (safeWikiURL(href) && /^https?:\//i.test(href)) dom.src = href
    return true
  }
  update(initial)
  return {dom,update,destroy:clear}
}

function insertLink(view: EditorView, href: string, title: string) {
  const {state} = view
  const mark = marks.link.create({href})
  if (state.selection.empty) view.dispatch(state.tr.replaceSelectionWith(wikiSchema.text(title || href,[mark]), false).scrollIntoView())
  else view.dispatch(state.tr.addMark(state.selection.from,state.selection.to,mark).scrollIntoView())
  view.focus()
}

export default function KnowledgeEditor(props: EditorProps & {
  ref?: Ref<KnowledgeEditorHandle>
}) {
  const {ref,page,space,accountId,editable,onStatus,onRevoked,onAttachment,onLink,onSpaceChanged,toolbar} = props
  const spaceId = page?.spaceId ?? space!.id
  const pageId = page?.id
  const markdown = page?.markdown ?? space?.markdown ?? ''
  const editor = useRef<HTMLDivElement>(null)
  const sourceInput = useRef<HTMLTextAreaElement>(null)
  const view = useRef<EditorView>(null)
  const session = useRef<WikiEditorSession>(null)
  const report = useErrorReporter()
  const [tools, setTools] = useState<ToolMenu>()
  const [link, setLink] = useState(false)
  const [reference, setReference] = useState<HTMLButtonElement>()
  const referencePicked = useRef(false)
  const [recovery, setRecovery] = useState(false)
  const [mode, setMode] = useState(preferredMode)
  const [switching, setSwitching] = useState(false)
  const [status, setStatus] = useState<WikiSyncStatus>()
  const rendered = mode === 'render'
  const renderEditable = editable && rendered && !switching
  const options = useRef({editable:renderEditable,onStatus,onRevoked,onLink,onSpaceChanged,mode})
  options.current = {editable:renderEditable,onStatus,onRevoked,onLink,onSpaceChanged,mode}

  useEffect(() => {
    if (!editor.current) return
    const plugins = [
      presencePlugin(), history(),
      inputRules({rules:[
        textblockTypeInputRule(/^(#{1,6})\s$/,nodes.heading,match => ({level:match[1].length})),
        textblockTypeInputRule(/^```([a-z0-9_+-]*)\s$/,nodes.code_block,match => ({params:match[1]})),
        wrappingInputRule(/^>\s$/,nodes.blockquote), wrappingInputRule(/^\s*[-*+]\s$/,nodes.bullet_list),
        wrappingInputRule(/^(\d+)\.\s$/,nodes.ordered_list,match => ({order:Number(match[1])})),
      ]}),
      keymap({
        'Mod-b':toggleMark(marks.strong), 'Mod-i':toggleMark(marks.em), 'Mod-z':undo, 'Mod-Shift-z':redo, 'Mod-y':redo,
        'Enter':splitListItem(nodes.list_item), 'Tab':sinkListItem(nodes.list_item), 'Shift-Tab':liftListItem(nodes.list_item),
      }),
      keymap(baseKeymap), tableEditing(),
    ]
    function publish(status: WikiSyncStatus) {
      const current = view.current
      if (current) {
        current.updateState(current.state.apply(current.state.tr
          .setMeta('wiki-presence-revision', Number(status.revision)).setMeta(presence,status.viewers)))
      }
      setStatus(status)
      if (status.mode) setMode(status.mode)
      options.current.onStatus(status)
    }
    const revoked = () => options.current.onRevoked()
    const synchronizer = page
      ? new WikiCollaboration(accountId,{spaceId,pageId:page.id},plugins,publish,revoked)
      : new SpaceWikiSession(space,plugins,publish,updated => options.current.onSpaceChanged?.(updated),revoked)
    const snapshot = page ?? {revision:space.metadataRevision,markdown}
    session.current = synchronizer
    const current = new EditorView(editor.current, {
      state:synchronizer.state(snapshot), editable:() => options.current.editable,
      attributes:() => ({class:'wiki-prose',role:'textbox','aria-label':page ? '页面正文' : '空间正文','aria-multiline':'true',
        'aria-readonly':String(!options.current.editable),tabindex:'0'}),
      nodeViews:{list_item:taskNodeView,image:imageNodeView},
      dispatchTransaction(transaction) {
        const previous = current.state
        const next = previous.apply(transaction)
        if (transaction.docChanged) {
          try {
            checkWikiDocument(next.doc)
            if (new TextEncoder().encode(serializeWikiMarkdown(next.doc)).length > maxWikiMarkdownBytes) throw new Error('Page exceeds the Markdown size limit')
          } catch {
            report(new DisplayError('编辑内容超出页面支持范围，原内容已保留'))
            return
          }
        }
        current.updateState(next)
        synchronizer.changed()
      },
      handleKeyDown(view, event) {
        if (event.isComposing || view.composing || event.key === 'Process' || !options.current.editable) return false
        if (event.key === 'k' && (event.metaKey || event.ctrlKey)) {
          event.stopPropagation()
          setLink(true)
          return true
        }
        return false
      },
      handleClick(view, _pos, event) {
        const target = event.target instanceof Element ? event.target.closest('a') : null
        const href = target?.getAttribute('href')
        if (!href || (!event.metaKey && !event.ctrlKey && view.editable)) return false
        if (isKnowledgeAttachmentHref(href)) {
          void downloadKnowledgeAttachment(href,target?.textContent || '附件').catch(report)
          return true
        }
        return options.current.onLink(href)
      },
    })
    view.current = current
    synchronizer.connect(current,snapshot,options.current.mode)
    return () => {
      synchronizer.close()
      current.destroy()
      view.current = null
      session.current = null
    }
  }, [accountId,pageId,spaceId,report])

  useEffect(() => {view.current?.setProps({editable:() => renderEditable})}, [renderEditable])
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
        current.dispatch(current.state.tr.replaceSelectionWith(nodes.image.create({src:href,alt:file.name})).scrollIntoView())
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
    applySourceEdit(field,{from,to,text:markdownLink(href,title || value.slice(from,to) || href,image)})
  }

  function addLink(href: string, title: string) {
    if (!rendered) insertSourceLink(href,title)
    else if (view.current) insertLink(view.current,href,title)
  }

  function editSource(value: string) {
    session.current?.editSource(value)
  }

  function applySourceEdit(field: HTMLTextAreaElement, {from,to,text,selectFrom = from + text.length,selectTo = selectFrom}: SourceEdit) {
    field.focus({preventScroll:true})
    if (field.value.slice(from,to) !== text) {
      field.setSelectionRange(from,to)
      // Use the browser's edit command so toolbar edits enter the same undo history as typing.
      if (document.activeElement !== field || !document.execCommand(text ? 'insertText' : 'delete',false,text)) {
        field.setRangeText(text,from,to)
        editSource(field.value)
      }
    }
    field.setSelectionRange(selectFrom,selectTo)
  }

  function apply(command: Command) {
    const current = view.current
    if (!current || !editable) return
    command(current.state, current.dispatch, current)
    current.focus()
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
      disabled:!rendered && (!range || (typeof source === 'function' && !source(range,table))),
      action:() => {
        if (rendered) {
          apply(command)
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
        if (edit) applySourceEdit(current,edit)
      },
    }))
  }

  function copyMarkdown() {
    void (session.current?.markdown() ?? Promise.resolve(markdown))
      .then(text => navigator.clipboard.writeText(text)).catch(report)
  }

  const insertionItems = [
    {id:'reference',label:'引用页面或空间',icon:<Link2 aria-hidden="true" />,action:openReference},
    {id:'link',label:'插入链接',icon:<Link2 aria-hidden="true" />,action:() => setLink(true)},
    ...(onAttachment ? [{id:'upload',label:'上传附件',icon:<Paperclip aria-hidden="true" />,action:() => onAttachment(false)}] : []),
  ]
  function menuItems(group: ToolGroup) {
    if (group === 'text') return itemsFor(textCommands)
    if (group === 'table') return itemsFor(tableCommands,true)
    return [...insertionItems,...itemsFor(blockCommands),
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
      try {localStorage.setItem(modeStorageKey,next)} catch {}
      return true
    } catch (reason) {
      if (session.current === current) report(reason)
      return false
    } finally {
      if (session.current === current) setSwitching(false)
    }
  }
  function menuButton(group: ToolGroup, Icon: LucideIcon) {
    return <button type="button" aria-label={menuLabels[group]} title={menuLabels[group]} aria-haspopup="menu"
      aria-expanded={tools?.group === group} disabled={switching} onMouseDown={event => event.preventDefault()} onClick={event => {
        setTools(tools?.group === group ? undefined : {group,anchor:event.currentTarget})
      }}><Icon aria-hidden="true" /></button>
  }

  const draft = status?.draft
  const source = status?.source
  const conflict = status?.conflict ?? source?.conflict
  return <>
    {toolbar && createPortal(<div className="wiki-editor-toolbar">
      <div className="wiki-editor-modes" role="group" aria-label="正文模式" aria-busy={switching}>
        {editorModes.map(([value,label]) => <button key={value} type="button" aria-pressed={mode === value}
          aria-disabled={switching} onClick={() => void chooseMode(value)}>{label}</button>)}
      </div>
      <div className="wiki-editor-tools" role="group" aria-label={editable ? '页面排版' : '正文工具'}>
        {editable && menuButton('text',Type)}
        {editable && onAttachment && <button type="button" aria-label="插入图片" title="插入图片" disabled={switching}
          onMouseDown={event => event.preventDefault()} onClick={() => onAttachment(true)}>
          <Image aria-hidden="true" />
        </button>}
        {editable && menuButton('table',Table2)}
        {editable && menuButton('insert',Plus)}
        {!editable && <button type="button" aria-label="复制 Markdown" title="复制 Markdown" onClick={copyMarkdown}><Copy aria-hidden="true" /></button>}
      </div>
    </div>,toolbar)}
    {editable && tools && <SidebarMenu anchor={tools.anchor} label={menuLabels[tools.group]} close={() => setTools(undefined)} compact
      items={menuItems(tools.group).map(item => ({...item,
        action:() => {setTools(undefined);item.action()}}))} />}
    {draft !== undefined && <div className="wiki-state wiki-editor-notice">
      <p role="status">服务器恢复了页面版本，先前的本地编辑已保留。</p>
      <button type="button" className="chip" onClick={() => setRecovery(true)}>查看本地草稿</button>
    </div>}
    {status?.error && status.dirty && editable && !conflict && <div className="wiki-editor-notice">
      <button type="button" className="chip" onClick={() => session.current?.retry()}>重试保存</button>
    </div>}
    {conflict && <div className="wiki-editor-notice">
      <p role="alert">服务器上有更新。你可以采用最新原文，或核对后保存下方的草稿。</p>
      <details><summary>查看服务器原文</summary><pre>{conflict.markdown}</pre></details>
      <div className="wiki-editor-notice-actions">
        <button type="button" className="chip" disabled={!editable} onClick={() => session.current?.resolveConflict(true)}>采用服务器原文</button>
        <button type="button" className="chip" disabled={!editable} onClick={() => session.current?.resolveConflict(false)}>保存当前草稿</button>
      </div>
    </div>}
    <div className="wiki-editor-mount" ref={editor} hidden={!rendered} />
    {!rendered && <div className="wiki-editor-mount wiki-source-editor">
      <textarea ref={sourceInput} className="wiki-prose wiki-source-input" aria-label="Markdown 正文"
        value={source?.markdown ?? markdown} readOnly={!editable || switching} spellCheck={false} autoCapitalize="off"
        placeholder={editable ? '输入 Markdown…' : undefined}
        onChange={event => editSource(event.target.value)}
        onCompositionStart={() => session.current?.composeSource(true)}
        onCompositionEnd={() => session.current?.composeSource(false)}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing || event.key === 'Process' || !editable || switching) return
          if (event.key === 'k' && (event.metaKey || event.ctrlKey)) {
            event.preventDefault()
            event.stopPropagation()
            setLink(true)
          }
        }} />
    </div>}
    {editable && reference && <KnowledgePicker title="引用页面或空间" pick={item => {
      referencePicked.current = true
      addLink(knowledgePath(item),item.title)
    }} close={closeReference} />}
    {link && <Dialog title="插入链接" close={() => setLink(false)}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const values = new FormData(event.currentTarget)
        const href = String(values.get('href')).trim()
        if (!safeWikiURL(href)) return report(new DisplayError('链接地址无效'))
        addLink(href,String(values.get('title') || ''))
        setLink(false)
      }}><label>链接地址<input name="href" autoFocus required /></label><label>显示文字<input name="title" /></label>
        <div className="dialog-actions"><button className="primary">插入链接</button></div>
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
          session.current?.changeSource(draft)
          session.current?.clearDraft?.()
          setRecovery(false)
        })}>应用草稿</button>}
      </div>
    </Dialog>}
  </>
}
