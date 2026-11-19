import { useEffect, useImperativeHandle, useRef, useState, type Ref } from 'react'
import { Bold, Code as CodeIcon, Heading2, Image, Italic, Link2, List, ListChecks, ListOrdered, Minus, Paperclip, Quote, Redo2, Table2, Undo2 } from 'lucide-react'
import { baseKeymap, setBlockType, toggleMark, wrapIn } from 'prosemirror-commands'
import { getVersion, sendableSteps } from 'prosemirror-collab'
import { history, redo, undo } from 'prosemirror-history'
import { inputRules, textblockTypeInputRule, wrappingInputRule } from 'prosemirror-inputrules'
import { keymap } from 'prosemirror-keymap'
import type { Node } from 'prosemirror-model'
import { liftListItem, sinkListItem, splitListItem, wrapInList } from 'prosemirror-schema-list'
import { Plugin, PluginKey, type Command } from 'prosemirror-state'
import { addColumnAfter, addRowAfter, deleteColumn, deleteRow, deleteTable, tableEditing } from 'prosemirror-tables'
import { Decoration, DecorationSet, EditorView, type NodeView } from 'prosemirror-view'
import { Dialog } from './dialog'
import { useErrorReporter } from './error-provider'
import { downloadKnowledgeAttachment, isKnowledgeAttachmentHref, knowledgeAttachmentHref, readKnowledgeAttachment } from './knowledge-api'
import { knowledgePath, type KnowledgeRoute } from './knowledge-route'
import type { KnowledgeAttachment, KnowledgePage, KnowledgePagePresence } from './rpc/clara/v1/knowledge_spaces_pb'
import { WikiCollaboration } from './wiki-collaboration'
import { checkWikiDocument, maxWikiMarkdownBytes, parseWikiMarkdown, safeWikiURL, serializeWikiMarkdown, wikiSchema } from './wiki-document'
import 'prosemirror-view/style/prosemirror.css'
import 'prosemirror-tables/style/tables.css'

const {nodes, marks} = wikiSchema
const colors = ['#e05b9a', '#6a75d8', '#378a74', '#c77b35', '#657bcb']
const presence = new PluginKey<DecorationSet>('wiki-presence')

export type WikiSyncStatus = {
  revision: bigint; dirty: boolean; connection: 'connecting' | 'live' | 'offline';
  viewers: KnowledgePagePresence[]; draft?: string; error?: string
}

export type KnowledgeEditorHandle = {
  markdown: () => string;
  insertAttachment: (file: KnowledgeAttachment) => void;
  insertLink: (route: KnowledgeRoute, title: string) => void;
  reset: (page: KnowledgePage) => void
}

type EditorProps = {
  page: KnowledgePage; accountId: string; editable: boolean; onStatus: (status: WikiSyncStatus) => void;
  onRevoked: () => void; onAttachment: (imagesOnly: boolean) => void; onReference: () => void;
  onLink: (href: string) => boolean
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

export default function KnowledgeEditor({ref, page, accountId, editable, onStatus, onRevoked, onAttachment, onReference, onLink}: EditorProps & {
  ref?: Ref<KnowledgeEditorHandle>
}) {
  const editor = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView>(null)
  const session = useRef<WikiCollaboration>(null)
  const options = useRef({editable,onStatus,onRevoked,onAttachment,onReference,onLink})
  options.current = {editable,onStatus,onRevoked,onAttachment,onReference,onLink}
  const report = useErrorReporter()
  const [slash, setSlash] = useState(false)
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
      if (current) current.updateState(current.state.apply(current.state.tr
        .setMeta('wiki-presence-revision', Number(status.revision)).setMeta(presence,status.viewers)))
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
        synchronizer.changed()
      },
      handleKeyDown(view, event) {
        if (event.isComposing || !options.current.editable) return false
        const {empty,$from} = view.state.selection
        if (event.key === '/' && empty && $from.parent.type === nodes.paragraph && !$from.parent.textContent) {
          setSlash(true)
          return true
        }
        if (event.key === '@' && empty && $from.parent.type === nodes.paragraph && !$from.parent.textContent) {
          options.current.onReference()
          return true
        }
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

  function apply(command: Command) {
    const current = view.current
    if (!current || !editable) return
    command(current.state, current.dispatch, current)
    current.focus()
  }

  const commands = [
    {label:'粗体',icon:Bold,command:toggleMark(marks.strong)},
    {label:'斜体',icon:Italic,command:toggleMark(marks.em)},
    {label:'小标题',icon:Heading2,command:setBlockType(nodes.heading,{level:2})},
    {label:'无序列表',icon:List,command:wrapInList(nodes.bullet_list)},
    {label:'有序列表',icon:ListOrdered,command:wrapInList(nodes.ordered_list)},
    {label:'任务清单',icon:ListChecks,command:task},
    {label:'引用',icon:Quote,command:wrapIn(nodes.blockquote)},
    {label:'代码块',icon:CodeIcon,command:setBlockType(nodes.code_block)},
    {label:'分隔线',icon:Minus,command:insertBlock(() => nodes.horizontal_rule.create())},
    {label:'表格',icon:Table2,command:insertBlock(table)},
  ]
  function openSource() {
    const current = view.current
    if (!current) return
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
  return <div className="wiki-editor">
    <div className="wiki-format" role="toolbar" aria-label="页面排版">
      {editable && <>
        {commands.filter(item => ['粗体','斜体','小标题','无序列表','任务清单','代码块','表格'].includes(item.label)).map(({label,icon:Icon,command}) =>
          <button key={label} type="button" className="icon" aria-label={label} title={label} onMouseDown={event => event.preventDefault()} onClick={() => apply(command)}><Icon /></button>)}
        <button type="button" className="icon" aria-label="插入链接" title="插入链接" onClick={() => setLink(true)}><Link2 /></button>
        <button type="button" className="icon" aria-label="插入图片" title="插入图片" onClick={() => onAttachment(true)}><Image /></button>
        <button type="button" className="icon" aria-label="上传附件" title="上传附件" onClick={() => onAttachment(false)}><Paperclip /></button>
        <button type="button" className="icon" aria-label="撤销" title="撤销" onClick={() => apply(undo)}><Undo2 /></button>
        <button type="button" className="icon" aria-label="重做" title="重做" onClick={() => apply(redo)}><Redo2 /></button>
        <details className="wiki-insert-tools"><summary>插入</summary><div>
          <button type="button" onClick={() => setSlash(true)}>内容块</button>
          <button type="button" onClick={onReference}>引用页面</button>
          <button type="button" onClick={() => apply(addRowAfter)}>添加表格行</button>
          <button type="button" onClick={() => apply(addColumnAfter)}>添加表格列</button>
          <button type="button" onClick={() => apply(deleteRow)}>删除表格行</button>
          <button type="button" onClick={() => apply(deleteColumn)}>删除表格列</button>
          <button type="button" onClick={() => apply(deleteTable)}>删除表格</button>
        </div></details>
      </>}
      <button type="button" className="chip wiki-source" onClick={openSource}>Markdown</button>
    </div>
    {draft && <div className="wiki-state" role="status">服务器恢复了页面版本，先前的本地编辑已保留。
      <button type="button" className="chip" onClick={() => {
        setMarkdown({source:draft,revision:getVersion(view.current!.state)})
        session.current?.clearDraft()
        setDraft('')
      }}>查看本地草稿</button></div>}
    <div className="wiki-editor-mount" ref={editor} />
    {slash && <Dialog title="插入内容块" close={() => {setSlash(false);view.current?.focus()}} className="wiki-block-dialog">
      <div className="wiki-block-options">{commands.map(({label,icon:Icon,command}) => <button key={label} className="nav-row"
        onClick={() => {setSlash(false);apply(command);requestAnimationFrame(() => view.current?.focus())}}><Icon />{label}</button>)}
        <button className="nav-row" onClick={() => {setSlash(false);onReference()}}><Link2 />引用页面</button>
        <button className="nav-row" onClick={() => {setSlash(false);onAttachment(true)}}><Image />插入图片</button>
        <button className="nav-row" onClick={() => {setSlash(false);onAttachment(false)}}><Paperclip />上传附件</button>
      </div>
    </Dialog>}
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
  </div>
}
