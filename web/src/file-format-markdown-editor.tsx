import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Image, Link2, Plus, Table2, Type, type LucideIcon } from 'lucide-react'
import type { Node } from 'prosemirror-model'
import { EditorState } from 'prosemirror-state'
import { EditorView, type NodeView } from 'prosemirror-view'
import { Dialog } from './dialog'
import { openFileMarkdown } from './file-markdown-source'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import { safeWikiURL, wikiSchema } from './wiki-document'
import { applySourceEdit, blockCommands, insertLink, markdownEditorModes, markdownEditorPlugins, markdownLink, readSourceRange, tableCommands, taskNodeView, textCommands, type EditorCommand } from './wiki-editor-commands'
import { findWikiSourceTable } from './wiki-source-table'
import 'prosemirror-view/style/prosemirror.css'
import 'prosemirror-tables/style/tables.css'
import './knowledge-editor-controls.css'

type ToolGroup = 'text' | 'table' | 'insert'
const toolLabels: Record<ToolGroup, string> = {text: '文字样式', table: '表格', insert: '插入'}

function fileImageNodeView(initial: Node): NodeView {
  const dom = document.createElement('span')
  dom.contentEditable = 'false'
  function update(image: Node) {
    if (image.type !== initial.type) return false
    dom.textContent = image.attrs.alt || '图片'
    return true
  }
  update(initial)
  return {dom, update}
}

export default function FileMarkdownEditor({source, change, changeRendered, preview, toolbar, focusOnMount = true}: {
  source: string
  change: (value: string) => void
  changeRendered: (write?: () => string) => void
  preview: (value: string) => ReactNode
  toolbar?: HTMLElement | null
  focusOnMount?: boolean
}) {
  const [renderSession, setRenderSession] = useState<ReturnType<typeof openFileMarkdown> | null | undefined>(() => {
    try {
      return openFileMarkdown(source)
    } catch {
      return undefined
    }
  })
  const [tools, setTools] = useState<{group: ToolGroup; anchor: HTMLButtonElement}>()
  const [insert, setInsert] = useState<'link' | 'image'>()
  const [addressError, setAddressError] = useState('')
  const [editError, setEditError] = useState('')
  const sourceInput = useRef<HTMLTextAreaElement>(null)
  const focusMode = useRef(false)
  const mount = useRef<HTMLDivElement>(null)
  const editor = useRef<EditorView>(null)
  const changeRef = useRef(change)
  changeRef.current = change
  const changeRenderedRef = useRef(changeRendered)
  changeRenderedRef.current = changeRendered
  const rendered = renderSession !== undefined

  useLayoutEffect(() => {
    if (renderSession === undefined) {
      if (focusOnMount || focusMode.current) sourceInput.current?.focus({preventScroll: true})
      return
    }
    if (!renderSession || !mount.current) return
    const view = new EditorView(mount.current, {
      state: EditorState.create({doc: renderSession.doc, plugins: markdownEditorPlugins()}),
      attributes: {class: 'wiki-prose', role: 'textbox', 'aria-label': 'Markdown 正文', 'aria-multiline': 'true'},
      nodeViews: {list_item: taskNodeView, image: fileImageNodeView},
      dispatchTransaction(transaction) {
        const next = view.state.apply(transaction)
        const changed = !next.doc.eq(view.state.doc)
        view.updateState(next)
        if (changed) {
          changeRenderedRef.current(next.doc.eq(renderSession.doc) ? undefined : () => renderSession.write(next.doc))
          setEditError('')
        }
      },
      handleKeyDown(current, event) {
        if (current.composing || event.isComposing || event.key !== 'k' || !(event.metaKey || event.ctrlKey)) return false
        startInsert('link')
        return true
      },
      handleClick(_view, _pos, event) {
        if (!(event.target instanceof Element && event.target.closest('a'))) return false
        event.preventDefault()
        return true
      },
    })
    editor.current = view
    if (focusOnMount || focusMode.current) view.focus()
    return () => {
      editor.current = null
      view.destroy()
    }
  }, [renderSession, focusOnMount])

  function chooseMode(mode: 'source' | 'render') {
    if ((mode === 'render') === rendered || editor.current?.composing) return
    focusMode.current = true
    setTools(undefined)
    setEditError('')
    if (mode === 'source') {
      if (renderSession && editor.current) {
        try {
          change(renderSession.write(editor.current.state.doc))
        } catch {
          setEditError('无法转换当前编辑。请撤销最近的更改后重试。')
          return
        }
      }
      setRenderSession(undefined)
      return
    }
    try {
      setRenderSession(openFileMarkdown(source))
    } catch {
      setRenderSession(null)
    }
  }

  function startInsert(type: 'link' | 'image') {
    setAddressError('')
    setInsert(type)
  }

  function addReference(href: string, label: string) {
    setInsert(undefined)
    window.requestAnimationFrame(() => {
      const view = editor.current
      const field = sourceInput.current
      if (view && insert === 'link') {
        insertLink(view, href, label)
      } else if (view) {
        const {state} = view
        view.dispatch(state.tr.replaceSelectionWith(wikiSchema.nodes.image.create({src: href, alt: label})).scrollIntoView())
        view.focus()
      } else if (field) {
        const {value, from, to} = readSourceRange(field)
        applySourceEdit(field, {from, to, text: markdownLink(href, label || value.slice(from, to) || href, insert === 'image')}, changeRef.current)
      }
    })
  }

  function commandItems(commands: EditorCommand[], table = false): SidebarMenuItem[] {
    const field = sourceInput.current
    const currentRange = field && !rendered ? readSourceRange(field) : undefined
    const currentTable = table && currentRange ? findWikiSourceTable(currentRange) : undefined
    return commands.map(({label, icon: Icon, command, source: format}) => ({
      id: label,
      label,
      icon: <Icon aria-hidden="true" />,
      disabled: rendered ? !editor.current || !command(editor.current.state) :
        !currentRange || typeof format === 'function' && !format(currentRange, currentTable),
      action: () => {
        setTools(undefined)
        const view = editor.current
        if (view) {
          command(view.state, view.dispatch, view)
          view.focus()
        } else if (field) {
          if (typeof format === 'string') {
            field.focus({preventScroll: true})
            document.execCommand(format)
            return
          }
          const range = readSourceRange(field)
          const edit = format(range, table ? findWikiSourceTable(range) : undefined)
          if (edit) applySourceEdit(field, edit, change)
        }
      },
    }))
  }

  function toolButton(group: ToolGroup, Icon: LucideIcon) {
    return <button type="button" aria-label={toolLabels[group]} title={toolLabels[group]} aria-haspopup="menu"
      aria-expanded={tools?.group === group} onMouseDown={event => event.preventDefault()}
      onClick={event => setTools(tools?.group === group ? undefined : {group, anchor: event.currentTarget})}>
      <Icon aria-hidden="true" />
    </button>
  }

  const commands = tools?.group === 'text' ? commandItems(textCommands) : tools?.group === 'table' ?
    commandItems(tableCommands, true) : [
      {id: 'link', label: '插入链接', icon: <Link2 aria-hidden="true" />, action: () => {setTools(undefined); startInsert('link')}},
      ...commandItems(blockCommands),
    ]

  const controls = <div className="wiki-editor-toolbar">
    <div className="wiki-editor-modes" role="group" aria-label="正文模式">
      {markdownEditorModes.map(([mode, label]) => <button key={mode} type="button"
        aria-pressed={rendered === (mode === 'render')} onClick={() => chooseMode(mode)}>{label}</button>)}
    </div>
    {renderSession !== null && <div className="wiki-editor-tools" role="group" aria-label="正文排版">
      {toolButton('text', Type)}
      <button type="button" aria-label="插入图片" title="插入图片" onMouseDown={event => event.preventDefault()}
        onClick={() => startInsert('image')}><Image aria-hidden="true" /></button>
      {toolButton('table', Table2)}
      {toolButton('insert', Plus)}
    </div>}
  </div>

  return <div className="file-markdown-editor">
    {toolbar === undefined ? controls : toolbar && createPortal(controls, toolbar)}
    {tools && <SidebarMenu anchor={tools.anchor} label={toolLabels[tools.group]} items={commands} align="end" compact
      portal={tools.anchor.closest('dialog[open]') ?? undefined} close={() => setTools(undefined)} />}
    {renderSession === null && <p role="status">此文件含渲染编辑无法保留的语法，请在原文中编辑。</p>}
    {editError && <p role="alert">{editError}</p>}
    {rendered && <div ref={mount} className="file-text-editor-surface file-markdown-rendered">
      {renderSession === null && preview(source)}
    </div>}
    <div hidden={rendered} className="file-text-editor-surface">
      <textarea ref={sourceInput} className="file-format-text-editor" aria-label="Markdown 原文"
        value={source} spellCheck={false} autoCapitalize="off" onChange={event => change(event.currentTarget.value)}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing || event.key !== 'k' || !(event.metaKey || event.ctrlKey)) return
          event.preventDefault()
          startInsert('link')
        }} />
    </div>
    {insert && <Dialog title={insert === 'image' ? '插入图片' : '插入链接'} close={() => setInsert(undefined)}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const values = new FormData(event.currentTarget)
        const href = String(values.get('href')).trim()
        if (!safeWikiURL(href) || insert === 'image' && /^mailto:/i.test(href)) {
          setAddressError('链接地址无效')
          return
        }
        addReference(href, String(values.get('label')))
      }}>
        <label>{insert === 'image' ? '图片地址' : '链接地址'}<input name="href" required autoFocus /></label>
        <label>{insert === 'image' ? '替代文字' : '显示文字'}<input name="label" /></label>
        {addressError && <p role="alert">{addressError}</p>}
        <div className="dialog-actions"><button type="submit" className="primary">插入</button></div>
      </form>
    </Dialog>}
  </div>
}
