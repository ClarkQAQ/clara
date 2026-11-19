import { useEffect, useImperativeHandle, useRef, useState, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { Bold, Code as CodeIcon, Heading2, Image, Italic, Link2, List, ListChecks, ListOrdered, Minus, Paperclip, Plus, Quote, Redo2, Table2, Type, Undo2, type LucideIcon } from 'lucide-react'
import { baseKeymap, setBlockType, toggleMark, wrapIn } from 'prosemirror-commands'
import { getVersion, sendableSteps } from 'prosemirror-collab'
import { history, redo, undo } from 'prosemirror-history'
import { inputRules, textblockTypeInputRule, wrappingInputRule } from 'prosemirror-inputrules'
import { keymap } from 'prosemirror-keymap'
import type { Node } from 'prosemirror-model'
import { liftListItem, sinkListItem, splitListItem, wrapInList } from 'prosemirror-schema-list'
import { Plugin, PluginKey, TextSelection, type Command } from 'prosemirror-state'
import { addColumnAfter, addRowAfter, deleteColumn, deleteRow, deleteTable, tableEditing } from 'prosemirror-tables'
import { Decoration, DecorationSet, EditorView, type NodeView } from 'prosemirror-view'
import { Dialog } from './dialog'
import { useErrorReporter } from './error-provider'
import { downloadKnowledgeAttachment, isKnowledgeAttachmentHref, knowledgeAttachmentHref, readKnowledgeAttachment } from './knowledge-api'
import { EditorPopover, EditorSuggestions, type EditorPopupItem, type EditorPopupKind } from './knowledge-editor-popover'
import { knowledgePath, type KnowledgeRoute } from './knowledge-route'
import type { KnowledgeAttachment, KnowledgePage, KnowledgePagePresence } from './rpc/clara/v1/knowledge_spaces_pb'
import { SidebarMenu } from './sidebar-menu'
import { WikiCollaboration } from './wiki-collaboration'
import { checkWikiDocument, maxWikiMarkdownBytes, parseWikiMarkdown, safeWikiURL, serializeWikiMarkdown, wikiSchema } from './wiki-document'
import 'prosemirror-view/style/prosemirror.css'
import 'prosemirror-tables/style/tables.css'
import './knowledge-editor-controls.css'

const {nodes, marks} = wikiSchema
const colors = ['#e05b9a', '#6a75d8', '#378a74', '#c77b35', '#657bcb']
const presence = new PluginKey<DecorationSet>('wiki-presence')

export type WikiSyncStatus = {
  revision: bigint; dirty: boolean; connection: 'connecting' | 'live' | 'offline';
  viewers: KnowledgePagePresence[]; draft?: string; error?: string
}

export type KnowledgeEditorHandle = {
  markdown: () => string;
  openSource: () => void;
  insertAttachment: (file: KnowledgeAttachment) => void;
  insertLink: (route: KnowledgeRoute, title: string) => void;
  reset: (page: KnowledgePage) => void
}

type EditorProps = {
  page: KnowledgePage; accountId: string; editable: boolean; onStatus: (status: WikiSyncStatus) => void;
  onRevoked: () => void; onAttachment: (imagesOnly: boolean) => void;
  onLink: (href: string) => boolean; toolbar?: HTMLElement | null
}

type EditorCommand = {label: string; icon: LucideIcon; command: Command}
type ToolGroup = 'text' | 'table' | 'insert'
type ToolMenu = {group: ToolGroup; anchor: HTMLButtonElement}
type EditorRange = {from: number; to: number}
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

const textCommands: EditorCommand[] = [
  {label:'粗体',icon:Bold,command:toggleMark(marks.strong)},
  {label:'斜体',icon:Italic,command:toggleMark(marks.em)},
  {label:'小标题',icon:Heading2,command:setBlockType(nodes.heading,{level:2})},
  {label:'普通段落',icon:Type,command:setBlockType(nodes.paragraph)},
  {label:'无序列表',icon:List,command:wrapInList(nodes.bullet_list)},
  {label:'有序列表',icon:ListOrdered,command:wrapInList(nodes.ordered_list)},
  {label:'任务清单',icon:ListChecks,command:task},
  {label:'引用',icon:Quote,command:wrapIn(nodes.blockquote)},
  {label:'代码块',icon:CodeIcon,command:setBlockType(nodes.code_block)},
]
const divider: EditorCommand = {label:'分隔线',icon:Minus,command:insertBlock(() => nodes.horizontal_rule.create())}
const insertTable: EditorCommand = {label:'插入表格',icon:Table2,command:insertBlock(table)}
const tableCommands: EditorCommand[] = [
  insertTable,
  {label:'添加表格行',icon:Plus,command:addRowAfter},
  {label:'添加表格列',icon:Plus,command:addColumnAfter},
  {label:'删除表格行',icon:Minus,command:deleteRow},
  {label:'删除表格列',icon:Minus,command:deleteColumn},
  {label:'删除表格',icon:Minus,command:deleteTable},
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

export default function KnowledgeEditor({ref, page, accountId, editable, onStatus, onRevoked, onAttachment, onLink, toolbar}: EditorProps & {
  ref?: Ref<KnowledgeEditorHandle>
}) {
  const editor = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView>(null)
  const session = useRef<WikiCollaboration>(null)
  const options = useRef({editable,onStatus,onRevoked,onLink})
  options.current = {editable,onStatus,onRevoked,onLink}
  const report = useErrorReporter()
  const [inline, setInline] = useState<EditorPopupKind>()
  const [tools, setTools] = useState<ToolMenu>()
  const [range, setRange] = useState<EditorRange>()
  const [link, setLink] = useState(false)
  const [markdown, setMarkdown] = useState<{source: string; revision: number}>()
  const [draft, setDraft] = useState('')
  const [sourceError, setSourceError] = useState('')

  useEffect(() => {
    if (!editor.current) return
    const synchronizer = new WikiCollaboration(accountId,{spaceId:page.spaceId,pageId:page.id}, [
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
    ], status => {
      const current = view.current
      if (current) {
        current.updateState(current.state.apply(current.state.tr
          .setMeta('wiki-presence-revision', Number(status.revision)).setMeta(presence,status.viewers)))
        updateTextRange(current)
      }
      if (status.draft) setDraft(status.draft)
      options.current.onStatus(status)
    }, () => options.current.onRevoked())
    session.current = synchronizer
    const current = new EditorView(editor.current, {
      state:synchronizer.state(page), editable:() => options.current.editable,
      attributes:{class:'wiki-prose',role:'textbox','aria-label':'页面正文','aria-multiline':'true',tabindex:'0'},
      nodeViews:{list_item:taskNodeView,image:imageNodeView},
      dispatchTransaction(transaction) {
        const previous = current.state
        const next = previous.apply(transaction)
        if (transaction.docChanged) {
          try {
            checkWikiDocument(next.doc)
            if (new TextEncoder().encode(serializeWikiMarkdown(next.doc)).length > maxWikiMarkdownBytes) throw new Error('页面大小超出限制')
          } catch {
            report(new Error('编辑内容超出页面支持范围，原内容已保留'))
            return
          }
        }
        current.updateState(next)
        updateTextRange(current)
        synchronizer.changed()
      },
      handleKeyDown(view, event) {
        if (event.isComposing || view.composing || event.key === 'Process' || !options.current.editable) return false
        if (event.key === 'k' && (event.metaKey || event.ctrlKey)) {
          event.stopPropagation()
          setLink(true)
          return true
        }
        if (event.metaKey || event.ctrlKey || event.altKey) return false
        const {empty,$from} = view.state.selection
        if (event.key === '/' && empty && $from.parent.type === nodes.paragraph && !$from.parent.textContent) {
          setInline('blocks')
          return true
        }
        if (event.key === '@' && empty && $from.parent.isTextblock && $from.parent.type !== nodes.code_block) {
          const offset = $from.parentOffset
          if (offset === 0 || /\s/u.test($from.parent.textBetween(offset - 1,offset,undefined,' '))) {
            setInline('reference')
            return true
          }
        }
        return false
      },
      handleDOMEvents: {
        focus(view) {updateTextRange(view);return false},
        blur(_view,event) {
          if (!(event.relatedTarget instanceof Element && event.relatedTarget.closest('.wiki-editor-selection-tools'))) setRange(undefined)
          return false
        },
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
    synchronizer.connect(current)
    return () => {
      synchronizer.close()
      current.destroy()
      view.current = null
      session.current = null
    }
  }, [accountId,page.id, page.spaceId, report])

  useEffect(() => {view.current?.setProps({editable:() => editable})}, [editable])

  useImperativeHandle(ref, () => ({
    markdown: () => view.current ? serializeWikiMarkdown(view.current.state.doc) : page.markdown,
    openSource,
    insertAttachment(file) {
      if (!view.current || !editable) return
      const href = knowledgeAttachmentHref({spaceId:page.spaceId,pageId:page.id},file.id)
      if (/^image\/(png|jpeg|webp|gif|avif)$/.test(file.contentType)) {
        view.current.dispatch(view.current.state.tr.replaceSelectionWith(nodes.image.create({src:href,alt:file.name})).scrollIntoView())
        view.current.focus()
      } else insertLink(view.current,href,file.name)
    },
    insertLink(route,title) {if (view.current && editable) insertLink(view.current,knowledgePath(route),title)},
    reset(updated) {session.current?.reset(updated)},
  }), [editable, page])

  function updateTextRange(current: EditorView) {
    const selection = current.state.selection
    const next = current.editable && current.hasFocus() && !current.composing && selection instanceof TextSelection && !selection.empty
      ? {from:selection.from,to:selection.to} : undefined
    setRange(previous => previous?.from === next?.from && previous?.to === next?.to ? previous : next)
  }

  function apply(command: Command) {
    const current = view.current
    if (!current || !editable) return
    command(current.state, current.dispatch, current)
    current.focus()
  }

  function position(from: number, to = from) {
    const current = view.current
    if (!current || to > current.state.doc.content.size) return
    try {
      const head = current.coordsAtPos(from)
      const end = from === to ? head : current.coordsAtPos(to)
      return {top:Math.min(head.top,end.top),bottom:Math.max(head.bottom,end.bottom),
        left:Math.min(head.left,end.left),right:Math.max(head.right,end.right)}
    } catch {return undefined}
  }

  function startInline(kind: EditorPopupKind) {
    setTools(undefined)
    setInline(kind)
  }

  function itemsFor(commands: EditorCommand[]): EditorPopupItem[] {
    return commands.map(({label,icon,command}) => ({id:label,label,icon,action:() => apply(command)}))
  }

  const insertionItems: EditorPopupItem[] = [
    {id:'reference',label:'引用页面或空间',icon:Link2,action:() => startInline('reference')},
    {id:'link',label:'插入链接',icon:Link2,action:() => setLink(true)},
    {id:'upload',label:'上传附件',icon:Paperclip,action:() => onAttachment(false)},
    ...itemsFor([divider]),
  ]
  const menuItems = {
    text:itemsFor(textCommands),
    table:itemsFor(tableCommands),
    insert:[{id:'blocks',label:'插入内容块',icon:Plus,action:() => startInline('blocks')},...insertionItems,
      ...itemsFor([{label:'撤销',icon:Undo2,command:undo},{label:'重做',icon:Redo2,command:redo}])],
  }

  function openSource() {
    const current = view.current
    if (!current) return
    setTools(undefined)
    setInline(undefined)
    setSourceError('')
    setMarkdown({source:serializeWikiMarkdown(current.state.doc),revision:getVersion(current.state)})
  }
  function saveSource() {
    const current = view.current
    if (!markdown || !current) return
    if (getVersion(current.state) !== markdown.revision || sendableSteps(current.state)) {
      setSourceError('页面已更新，请复制草稿后重新打开 Markdown。')
      return
    }
    try {
      const document = parseWikiMarkdown(markdown.source)
      if (new TextEncoder().encode(markdown.source).length > maxWikiMarkdownBytes) throw new Error('too long')
      current.dispatch(current.state.tr.replaceWith(0,current.state.doc.content.size,document.content))
      setMarkdown(undefined)
    } catch {
      setSourceError('无法处理这段 Markdown。请检查内容和页面大小。')
    }
  }
  function menuButton(group: ToolGroup, Icon: LucideIcon) {
    return <button type="button" aria-label={menuLabels[group]} title={menuLabels[group]} aria-haspopup="menu"
      aria-expanded={tools?.group === group} onMouseDown={event => event.preventDefault()} onClick={event => {
        setInline(undefined)
        setTools(tools?.group === group ? undefined : {group,anchor:event.currentTarget})
      }}><Icon aria-hidden="true" /></button>
  }

  return <>
    {editable && toolbar && createPortal(<div className="wiki-editor-tools" role="toolbar" aria-label="页面排版">
      {menuButton('text',Type)}
      <button type="button" aria-label="插入图片" title="插入图片" onMouseDown={event => event.preventDefault()} onClick={() => onAttachment(true)}>
        <Image aria-hidden="true" />
      </button>
      {menuButton('table',Table2)}
      {menuButton('insert',Plus)}
    </div>,toolbar)}
    {editable && tools && <SidebarMenu anchor={tools.anchor} label={menuLabels[tools.group]} close={() => setTools(undefined)} compact
      items={menuItems[tools.group].map(({id,label,icon:Icon,action}) => ({id,label,icon:<Icon aria-hidden="true" />,
        action:() => {setTools(undefined);action()}}))} />}
    {draft && <div className="wiki-state" role="status">服务器恢复了页面版本，先前的本地编辑已保留。
      <button type="button" className="chip" onClick={() => {
        setMarkdown({source:draft,revision:getVersion(view.current!.state)})
        session.current?.clearDraft()
        setDraft('')
      }}>查看本地草稿</button></div>}
    <div className="wiki-editor-mount" ref={editor} />
    {editable && range && !inline && !tools && !link && !markdown && <EditorPopover className="wiki-editor-selection-tools"
      anchor={() => position(range.from,range.to)} above close={() => setRange(undefined)}>
      <div className="wiki-editor-selection-actions" role="toolbar" aria-label="所选文字工具">
        {textCommands.slice(0,2).map(({label,icon:Icon,command}) => <button type="button" key={label} aria-label={label} title={label}
          onMouseDown={event => event.preventDefault()} onClick={() => apply(command)}><Icon aria-hidden="true" /></button>)}
        <button type="button" aria-label="插入链接" title="插入链接" onMouseDown={event => event.preventDefault()} onClick={() => setLink(true)}>
          <Link2 aria-hidden="true" />
        </button>
      </div>
    </EditorPopover>}
    {editable && inline && <EditorSuggestions key={inline} kind={inline} anchor={() => position(view.current?.state.selection.head ?? 0)}
      commands={[...itemsFor([...textCommands,insertTable]),...insertionItems,
        {id:'image',label:'插入图片',icon:Image,action:() => onAttachment(true)}]}
      pick={item => {if (view.current) insertLink(view.current,knowledgePath(item),item.title)}}
      dismiss={focus => {setInline(undefined);if (focus) view.current?.focus()}} />}
    {link && <Dialog title="插入链接" close={() => setLink(false)}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const values = new FormData(event.currentTarget)
        const href = String(values.get('href')).trim()
        if (!safeWikiURL(href)) return report(new Error('链接地址无效'))
        if (view.current) insertLink(view.current,href,String(values.get('title') || ''))
        setLink(false)
      }}><label>链接地址<input name="href" autoFocus required /></label><label>显示文字<input name="title" /></label>
        <div className="dialog-actions"><button className="primary">插入链接</button></div>
      </form>
    </Dialog>}
    {markdown && <Dialog title="页面 Markdown" close={() => setMarkdown(undefined)} className="wiki-source-dialog">
      <label className="work-form">Markdown 正文<textarea rows={16} value={markdown.source} readOnly={!editable}
        onChange={event => setMarkdown({...markdown,source:event.target.value})} /></label>
      {sourceError && <p role="alert">{sourceError}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={() => void navigator.clipboard.writeText(markdown.source).catch(report)}>复制 Markdown</button>
        {editable && <button type="button" className="primary" onClick={saveSource}>应用 Markdown</button>}
      </div>
    </Dialog>}
  </>
}
