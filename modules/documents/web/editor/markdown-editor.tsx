import { t } from '../../../../web/src/shared/i18n'
import { useMarkdownSession, type EditorProps } from './use-markdown-session'
import { textCursor, type TextCursor } from './text-cursor'
import { PresenceText } from './presence-text'
import { mapOffset } from './merge-source'
import { MarkdownRecovery } from './markdown-recovery'
import { useImperativeHandle, useLayoutEffect, useRef, useState, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { Copy, Image, Link2, Plus, Table2, Type, type LucideIcon } from 'lucide-react'
import { DocumentHeader } from '../document-header'
import { fileMarkdownHeader } from '../file-markdown-source'
import { execute } from './markdown-blocks'
import { EmbedDialog, embedLabels, MarkdownTools } from './markdown-tools'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { KnowledgePicker } from '@clara/knowledge/web/knowledge-picker'
import { knowledgePath } from '@clara/knowledge/web/knowledge-route'
import { SidebarMenu } from '../../../../web/src/shared/ui/sidebar-menu'
import type { WikiEditorMode } from './wiki-collaboration'
import { safeWikiURL, wikiSchema } from './wiki-schema'
import {
  applySourceEdit, insertLink, markdownLink, markdownCommands, markdownEditorModes, readSourceRange,
  type EditorCommand,
} from './wiki-editor-commands'
import { findWikiSourceTable } from './wiki-source-table'
import 'prosemirror-view/style/prosemirror.css'
import 'prosemirror-tables/style/tables.css'
import './markdown-editor.css'

export type MarkdownEditorHandle = {
  presence: (cursor?:TextCursor) => void
}

type ToolGroup = 'text' | 'table' | 'insert'
type ToolMenu = {group: ToolGroup; anchor: HTMLButtonElement}
const menuLabels: Record<ToolGroup,string> = {get text() { return t('documents.styles') },get table() { return t('documents.table') },get insert() { return t('documents.insert') }}

export default function MarkdownEditor(props: EditorProps & {
  ref?: Ref<MarkdownEditorHandle>
}) {
  const { ref, file, editable, toolbar } = props
  const {
    editor, session, view, instance, markdown, status, visualEditing,
    link, setLink, embed, setEmbed, reference, setReference, referencePicked, mode, setMode, insert,
  } = useMarkdownSession(props)
  const [header,setHeader] = useState(() => file?.name ? fileMarkdownHeader(file.source) : undefined)
  const sourceInput = useRef<HTMLTextAreaElement>(null)
  const report = useErrorReporter()
  const [tools, setTools] = useState<ToolMenu>()
  const [switching, setSwitching] = useState(false)
  const rendered = mode === 'render'
  const renderEditable = visualEditing && rendered && !switching

  useImperativeHandle(ref, () => ({
    presence: cursor => session.current?.setCursor?.(cursor),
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
    ...(!file ? [{id:'reference',label:t('documents.reference'),icon:<Link2 aria-hidden="true" />,action:openReference}] : []),
    {id:'link',label:t('documents.insertLink'),icon:<Link2 aria-hidden="true" />,action:() => setLink('link')},
  ]
  function menuItems(group: ToolGroup) {
    const {textCommands,tableCommands,blockCommands} = markdownCommands(view.current?.state.schema ?? wikiSchema)
    if (group === 'text') return itemsFor(textCommands)
    if (group === 'table') return itemsFor(tableCommands,true)
    const embeds = rendered ? (['math_inline','math_block','mermaid','footnote'] as const).map(type =>
      ({id:type,label:embedLabels[type],action:() => insert(type)})) : []
    return [...insertionItems,...embeds,...itemsFor(blockCommands),
      {id:'copy',label:t('documents.copyMarkdown'),icon:<Copy aria-hidden="true" />,action:copyMarkdown}]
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

  const source = status?.source
  const overlay = useRef<HTMLDivElement>(null)
  const lastSelection = useRef<{text:string; start:number; end:number; direction:'forward'|'backward'|'none'}>(undefined)
  function trackSource(input:HTMLTextAreaElement) {
    if (!props.page) return
    lastSelection.current = {text:input.value,start:input.selectionStart,end:input.selectionEnd,direction:input.selectionDirection}
    session.current?.setCursor?.(textCursor('markdown',input))
  }
  function scrollSource(input:HTMLTextAreaElement) {
    overlay.current?.scrollTo(input.scrollLeft,input.scrollTop)
  }
  useLayoutEffect(() => {
    const input = sourceInput.current
    if (!input) return
    scrollSource(input)
    const previous = lastSelection.current
    if (input !== document.activeElement || !previous || input.value === previous.text) return
    input.setSelectionRange(mapOffset(previous.text,input.value,previous.start),mapOffset(previous.text,input.value,previous.end),previous.direction)
    trackSource(input)
  }, [source?.markdown])
  return <>
    {file?.name && <DocumentHeader readOnly value={{
      title:header?.title || file.name, description:header?.description ?? '', tags:header?.tags ?? [],
    }} />}
    {instance && renderEditable && <MarkdownTools {...instance} wiki={!file} insert={insert} />}
    {instance && embed && renderEditable && <EmbedDialog editor={instance.editor} embed={embed} close={() => setEmbed(undefined)} />}
    {toolbar && createPortal(<div className="wiki-editor-toolbar">
      <div className="wiki-editor-modes" role="group" aria-label={t('documents.renderedMode')} aria-busy={switching}>
        {markdownEditorModes().map(([value,label]) => <button key={value} type="button" aria-pressed={mode === value}
          aria-disabled={switching} onClick={() => void chooseMode(value)}>{label}</button>)}
      </div>
      <div className="wiki-editor-tools" role="group" aria-label={t('documents.format')}>
        {editable && (!rendered || !status?.previewOnly) ? <>
          {menuButton('text',Type)}
          <TooltipButton label={t('documents.insertImage')} disabled={switching} onMouseDown={event => event.preventDefault()}
            onClick={() => insert('image')}><Image aria-hidden="true" /></TooltipButton>
          {menuButton('table',Table2)}
          {menuButton('insert',Plus)}
        </> : <TooltipButton label={t('documents.copyMarkdown')} onClick={copyMarkdown}><Copy aria-hidden="true" /></TooltipButton>}
      </div>
    </div>,toolbar)}
    {rendered && status?.previewOnly && editable && <p role="status" className="subtle">{t('documents.specialSyntax')}</p>}
    {editable && tools && <SidebarMenu portal={tools.anchor.closest('dialog') ?? document.body} anchor={tools.anchor} label={menuLabels[tools.group]} close={() => setTools(undefined)} compact
      items={menuItems(tools.group).map(item => ({...item,
        action:() => {setTools(undefined);item.action()}}))} />}
    <MarkdownRecovery status={status} editable={editable} switching={switching} chooseMode={chooseMode} session={session} />
    <div className="wiki-editor-mount" data-editable={visualEditing}
      style={{'--block-hint': JSON.stringify(t('documents.slashHint'))} as React.CSSProperties} ref={editor} hidden={!rendered} />
    {!rendered && <div className="wiki-editor-mount wiki-source-editor">
      <textarea ref={sourceInput} className="wiki-prose wiki-source-input" aria-label={t('documents.body')}
        value={source?.markdown ?? markdown} readOnly={!editable || switching} spellCheck={false} autoCapitalize="off"
        placeholder={editable ? t('documents.placeholder') : undefined}
        onChange={event => {editSource(event.target.value);trackSource(event.target)}}
        onSelect={event => trackSource(event.currentTarget)}
        onFocus={event => trackSource(event.currentTarget)}
        onScroll={event => scrollSource(event.currentTarget)}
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
      {props.page && <div ref={overlay} className="wiki-prose wiki-source-input wiki-source-overlay" aria-hidden="true">
        {!!status?.cursors?.length && <PresenceText text={(source?.markdown ?? markdown).replace(/\r\n?/g,'\n')} cursors={status.cursors} />}
      </div>}
    </div>}
    {editable && reference && <KnowledgePicker title={t('documents.reference')} pick={item => {
      referencePicked.current = true
      addLink(knowledgePath(item),item.title)
    }} close={closeReference} />}
    {link && <Dialog title={link === 'image' ? t('documents.imageLink') : t('documents.insertLink')} close={() => setLink(undefined)}>
      <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const values = new FormData(event.currentTarget)
        const href = String(values.get('href')).trim()
        if (!safeWikiURL(href)) return report(new DisplayError(() => t('documents.invalidLink')))
        const title = String(values.get('title') || '')
        const current = view.current
        if (link === 'link') addLink(href,title)
        else if (!rendered) insertSourceLink(href,title,true)
        else if (current) {
          current.dispatch(current.state.tr.replaceSelectionWith(current.state.schema.nodes.image.create({src:href,alt:title})))
          current.focus()
        }
        setLink(undefined)
      }}><label>{t('documents.linkUrl')}<input name="href" autoFocus required /></label><label>{link === 'image' ? t('documents.alt') : t('documents.linkText')}<input name="title" /></label>
        <div className="dialog-actions"><button className="primary">{t('documents.insert')}</button></div>
      </form>
    </Dialog>}
  </>
}
