import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { Editor } from '@tiptap/core'
import { AlignCenter, AlignLeft, AlignRight, ArrowDown, ArrowUp, Bold, Code, Copy, GripVertical, Italic, Link2, Plus, Strikethrough, Table2, Trash2, Type } from 'lucide-react'
import { toggleMark } from 'prosemirror-commands'
import { isInTable } from 'prosemirror-tables'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { alignColumn, applyEmbed, blockItems, changeBlock, execute, selectBlock, type InsertAction } from './markdown-blocks'
import type { MarkdownEmbed } from './markdown-nodes'
import { SidebarMenu, type SidebarMenuItem } from '../../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { markdownCommands } from './wiki-editor-commands'

export const embedLabels = {get math_inline() { return t('documents.inlineMath') }, get math_block() { return t('documents.mathBlock') }, get mermaid() { return t('documents.diagram') }, get footnote() { return t('documents.footnote') }, get language() { return t('documents.codeLanguage') }}
export function EmbedDialog({embed, editor, close}: {embed:MarkdownEmbed; editor:Editor; close:() => void}) {
  const {node,type} = embed
  const [issue, setIssue] = useState<'documents.required' | 'documents.backticks' | 'documents.changedContent'>()
  const language = type === 'language'
  const label = embedLabels[type]
  const value = language ? node?.attrs.params : node?.attrs.latex ?? node?.textContent
  return <Dialog title={label} close={close} className="md-embed-dialog">
    <form className="work-form" onSubmit={event => {
      event.preventDefault()
      const text = String(new FormData(event.currentTarget).get('value')).trim()
      if (!language && !text) return setIssue('documents.required')
      if (language && text.includes('`')) return setIssue('documents.backticks')
      if (!applyEmbed(editor.view,embed,text)) return setIssue('documents.changedContent')
      close()
    }}>
      {language || type === 'math_inline' || type === 'footnote' ?
        <input autoFocus aria-label={label} name="value" defaultValue={value} required={!language} spellCheck={false} /> :
        <textarea autoFocus aria-label={label} name="value" rows={7} defaultValue={value} required spellCheck={false} />}
      {issue && <p role="alert">{t(issue)}</p>}
      <div className="dialog-actions"><button type="button" className="chip" onClick={close}>{t('common.cancel')}</button>
        <button className="primary">{node ? t('documents.apply') : t('documents.insert')}</button></div>
    </form>
  </Dialog>
}

function SelectionTools({editor, link, block, blockOpen}: {
  editor:Editor; link:() => void; blockOpen:boolean; block:(anchor:HTMLButtonElement, pos:number) => void
}) {
  const ref = useRef<HTMLDivElement>(null)
  const [tools,setTools] = useState<{table:boolean; text:boolean; mobile:boolean}>()
  const [tableMenu,setTableMenu] = useState<HTMLButtonElement>()
  const {view} = editor
  const container = view.dom.closest('dialog') ?? document.body
  const {tableCommands} = markdownCommands(editor.schema)
  useLayoutEffect(() => {
    const media = matchMedia('(hover:none), (pointer:coarse)')
    let frame = 0
    function position() {
      const el = ref.current
      if (!el || view.isDestroyed) return
      const {from, to} = view.state.selection
      const first = view.coordsAtPos(from)
      const last = view.coordsAtPos(to)
      const rect = view.dom.getBoundingClientRect()
      const left = Math.max(8, Math.min((first.left + last.right - el.offsetWidth) / 2, window.innerWidth - el.offsetWidth - 8))
      const top = first.top > el.offsetHeight + 56 ? first.top - el.offsetHeight - 8 : last.bottom + 8
      el.style.left = left + 'px'
      el.style.top = top + 'px'
      el.style.visibility = first.top < Math.max(0,rect.top) - 2 || first.top > window.innerHeight ? 'hidden' : 'visible'
    }
    function update() {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        if (view.isDestroyed || ref.current?.contains(document.activeElement) || tableMenu || blockOpen) return
        const {selection} = view.state
        const table = isInTable(view.state)
        const text = !selection.empty && !!view.state.doc.textBetween(selection.from,selection.to)
        if (!view.hasFocus() || view.composing || (!table && !text && !media.matches)) setTools(undefined)
        else {
          setTools({text,table,mobile:media.matches})
          frame = requestAnimationFrame(position)
        }
      })
    }
    editor.on('transaction',update)
    document.addEventListener('scroll',position,true)
    window.addEventListener('resize',update)
    update()
    return () => {
      cancelAnimationFrame(frame)
      editor.off('transaction',update)
      document.removeEventListener('scroll',position,true)
      window.removeEventListener('resize',update)
    }
  }, [editor, view, tableMenu, blockOpen])
  if (!tools) return null
  const {marks} = editor.schema
  const formats = [[marks.strong,t('documents.bold'),Bold],[marks.em,t('documents.italic'),Italic],[marks.strike,t('documents.strike'),Strikethrough],[marks.code,t('documents.inlineCode'),Code]] as const
  const alignments = [['left',t('documents.alignLeft'),AlignLeft],['center',t('documents.alignCenter'),AlignCenter],['right',t('documents.alignRight'),AlignRight]] as const
  return createPortal(<div className="md-selection wiki-editor-tools" role="toolbar" aria-label={t('documents.format')} ref={ref}
    onMouseDown={event => event.preventDefault()}>
    {tools.mobile && <TooltipButton label={t('documents.blockActions')} onClick={event => {
      const {$from} = view.state.selection
      block(event.currentTarget, $from.depth ? $from.before(1) : $from.pos)
    }}><GripVertical /></TooltipButton>}
    {tools.text && <>
      {formats.map(([mark,label,Icon]) => <TooltipButton key={label} label={label} aria-pressed={editor.isActive(mark.name)}
        onClick={() => execute(view,toggleMark(mark))}><Icon /></TooltipButton>)}
      <TooltipButton label={t('documents.insertLink')} onClick={link}><Link2 /></TooltipButton>
    </>}
    {tools.table && <TooltipButton label={t('documents.tableActions')} aria-haspopup="menu" aria-expanded={!!tableMenu}
      onClick={event => setTableMenu(event.currentTarget)}><Table2 /></TooltipButton>}
    {tableMenu && <SidebarMenu compact label={t('documents.tableActions')} anchor={tableMenu} close={() => setTableMenu(undefined)} portal={container}
      items={[...tableCommands.slice(1), ...alignments.map(([align,label,icon]) => ({label,icon,command:alignColumn(align)}))]
        .map(({label,icon:Icon,command}) => ({id:label, label, icon:<Icon />, disabled:!command(view.state), action:() => {
          setTableMenu(undefined)
          execute(view,command)
        }}))} />}
  </div>,container)
}

export function MarkdownTools({editor, handle, insert, wiki}: {
  editor:Editor; handle:HTMLElement; insert:(action:InsertAction) => void; wiki:boolean
}) {
  const [menu, setMenu] = useState<{anchor:HTMLButtonElement; pos:number; add?:boolean}>()
  const {view} = editor
  function close() {
    if (!view.isDestroyed) view.dispatch(view.state.tr.setMeta('lockDragHandle',false))
    setMenu(undefined)
  }
  function open(anchor: HTMLButtonElement, pos: number, add = false) {
    if (pos < 0 || !Number.isInteger(pos)) return
    view.dispatch(view.state.tr.setMeta('lockDragHandle',true))
    setMenu({anchor, pos, add})
  }
  useEffect(() => {
    function key(event: KeyboardEvent) {
      if (!(event.ctrlKey || event.metaKey) || !event.shiftKey || event.isComposing) return
      const {$from} = view.state.selection
      if (!$from.depth) return
      const pos = $from.before(1)
      if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
        event.preventDefault()
        changeBlock(view,pos,event.key === 'ArrowUp' ? 'up' : 'down')
      }
    }
    view.dom.addEventListener('keydown',key)
    return () => view.dom.removeEventListener('keydown',key)
  },[view])

  function items({pos, add}: NonNullable<typeof menu>): SidebarMenuItem[] {
    const {doc} = view.state
    if (pos >= doc.content.size) return []
    const node = doc.nodeAt(pos)
    if (!node) return []
    const additions = blockItems(view,insert,wiki).map(({label,run}) => ({
      id:label,label,action:() => {
        close()
        if (node.isTextblock && !node.content.size && !node.type.spec.code) selectBlock(view,pos)
        else changeBlock(view,pos,'add')
        run()
      },
    }))
    if (add) return additions
    const changes = [['duplicate',t('documents.copyBlock'),Copy],['up',t('app.moveUp'),ArrowUp],['down',t('app.moveDown'),ArrowDown],['delete',t('documents.deleteBlock'),Trash2]] as const
    const items: SidebarMenuItem[] = [{id:'add',label:t('documents.insertBlock'),icon:<Plus />,items:additions}]
    if (node.isTextblock) {
      const formats = markdownCommands(editor.schema).textCommands.filter(command => command.keywords)
      items.push({id:'convert',label:t('documents.convert'),icon:<Type />,items:formats.map(({label,icon:Icon,command}) =>
        ({id:label,label,icon:<Icon />,action:() => {
          close()
          selectBlock(view,pos)
          execute(view,command)
        }}))})
    }
    return [
      ...items,
      ...changes.map(([action,label,Icon]) => ({
        id:action,label,icon:<Icon />,danger:action === 'delete',disabled:action === 'up' && pos === 0 ||
          action === 'down' && pos + node.nodeSize === view.state.doc.content.size,
        action:() => {close(); changeBlock(view,pos,action)},
      })),
    ]
  }
  return <>
    {createPortal(<>
      <TooltipButton label={t('documents.insertBlock')} aria-haspopup="menu" onClick={event => open(event.currentTarget,Number(handle.dataset.pos),true)}><Plus /></TooltipButton>
      <TooltipButton label={t('documents.blockActions')} tooltip={t('documents.reorder')} aria-haspopup="menu"
        onClick={event => open(event.currentTarget,Number(handle.dataset.pos))}><GripVertical /></TooltipButton>
    </>,handle)}
    {menu && <SidebarMenu compact label={menu.add ? t('documents.insertBlock') : t('documents.blockActions')} anchor={menu.anchor}
      portal={view.dom.closest('dialog') ?? document.body} items={items(menu)} close={close} />}
    <SelectionTools editor={editor} blockOpen={!!menu} link={() => insert('link')} block={open} />
  </>
}
