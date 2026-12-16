import { useImperativeHandle, useLayoutEffect, useRef, useState, type ReactPortal, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { closeHistory, undo } from 'prosemirror-history'
import { TextSelection, type EditorState } from 'prosemirror-state'
import { EditorView } from 'prosemirror-view'
import { transferFiles } from './composer-attachments'
import { inlineText, type InlinePart } from './composer-content'
import {
  clipboardParts, composerClipboard, composerFragment, composerParts, composerState, insertParts,
  searchQuery, separateEdit, startSearch, type ComposerRange, type ComposerSearch,
} from './composer-editor-state'
import { InlineReference } from './inline-reference'
import { punctuationEdit } from './smart-punctuation'
import 'prosemirror-view/style/prosemirror.css'
import './composer-editor.css'

export type { ComposerSearch }
export type ComposerEditorHandle = {
  dom: HTMLElement
  focus: (options?: FocusOptions) => void
  openMenu: () => void
  closeMenu: (keepText: boolean) => void
  insert: (parts: InlinePart[]) => void
  append: (text: string) => void
}

type Props = {
  ref?: Ref<ComposerEditorHandle>
  parts: readonly InlinePart[]
  onChange: (parts: InlinePart[]) => void
  onSearch?: (search?: ComposerSearch) => void
  onMenuKey?: (event: KeyboardEvent) => boolean
  onSend?: (alt: boolean) => void
  onFiles?: (files: File[], hasText: boolean) => void
  onActivity?: () => void
  onBlur?: () => void
  onNavigate?: () => void
  onComposing?: (active: boolean) => void
  readOnly?: boolean
  hidden?: boolean
  invalid?: boolean
  label: string
  placeholder?: string
  smartPunctuation?: boolean
  knowledgeEnabled?: boolean
  chatReferences?: boolean
  selectionRef?: {current: ComposerRange | undefined}
}

function mountEditor(dom: HTMLElement, props: {current: Props}, setPortals: React.Dispatch<React.SetStateAction<ReactPortal[]>>) {
  let menu: ReturnType<typeof startSearch>
  let substituted = false

  function rememberSelection() {
    const {selectionRef} = props.current
    const {from, to} = view.state.selection
    if (selectionRef) selectionRef.current = {from, to}
  }

  function closeMenu(keepText: boolean) {
    if (!menu) return
    const {original} = menu
    menu = undefined
    if (!keepText) view.updateState(original)
    rememberSelection()
    props.current.onSearch?.()
    if (!original.doc.eq(view.state.doc)) props.current.onChange(composerParts(view.state.doc.content))
  }

  function publish(state: EditorState, punctuation = false) {
    substituted = punctuation
    const changed = !view.state.doc.eq(state.doc)
    view.updateState(state)
    if (menu) {
      const {original, priority, trigger} = menu
      const query = searchQuery(original, state, trigger)
      if (query === undefined) closeMenu(true)
      else props.current.onSearch?.({priority, query})
      return
    }
    rememberSelection()
    if (changed) {
      props.current.onChange(composerParts(state.doc.content))
      props.current.onActivity?.()
    }
  }

  function copy(view: EditorView, event: ClipboardEvent) {
    if (!event.clipboardData || view.state.selection.empty) return false
    const parts = composerParts(view.state.selection.content().content)
    event.preventDefault()
    event.clipboardData.setData('text/plain', inlineText(parts))
    if (parts.some(part => part.case !== 'text')) event.clipboardData.setData(composerClipboard, JSON.stringify(parts))
    if (event.type === 'cut' && view.editable) view.dispatch(view.state.tr.deleteSelection().scrollIntoView())
    return true
  }

  const view = new EditorView({mount: dom}, {
    state: composerState(composerFragment(props.current.parts), props.current.selectionRef?.current),
    editable: () => !props.current.readOnly,
    attributes: (state): Record<string, string> => state.doc.content.size ? {} : {'data-empty': 'true'},
    nodeViews: {
      reference(node) {
        const dom = document.createElement('span')
        dom.contentEditable = 'false'
        let press: MouseEvent | undefined
        dom.onmousedown = event => {
          if (event.button !== 0) return
          press = event
          event.preventDefault()
        }
        dom.addEventListener('click', event => {
          if (!event.detail || !press || Math.hypot(event.clientX - press.clientX, event.clientY - press.clientY) < 5) return
          event.preventDefault()
          event.stopPropagation()
        }, true)
        const portal = createPortal(<InlineReference part={node.attrs.part} onNavigate={() => props.current.onNavigate?.()} />, dom)
        setPortals(current => [...current, portal])
        return {
          dom,
          stopEvent: event => event.type.startsWith('key'),
          destroy: () => setPortals(current => current.filter(item => item !== portal)),
        }
      },
    },
    dispatchTransaction(transaction) {
      if (!transaction.docChanged && transaction.selectionSet) closeHistory(transaction)
      publish(this.state.apply(transaction))
    },
    handleTextInput(view, from, to, text, defaultTransaction) {
      if (menu || view.composing || text.length !== 1) return false
      const transaction = defaultTransaction()
      if (transaction.getMeta('composition')) return false
      const {onSearch, knowledgeEnabled, smartPunctuation} = props.current
      menu = onSearch && startSearch(view.state, from, to, text, !!knowledgeEnabled)
      if (menu) {
        view.dispatch(closeHistory(transaction))
        return true
      }
      if (!smartPunctuation || !transaction.selection.empty) return false
      const caret = transaction.selection.from
      const edit = punctuationEdit(transaction.doc.textBetween(0, caret, '', '\uFFFC'))
      if (!edit) return false
      const typed = view.state.apply(transaction)
      publish(separateEdit(typed, typed.tr.insertText(edit.text, edit.from, caret)), true)
      return true
    },
    handleKeyDown(view, event) {
      if (event.isComposing || view.composing) return false
      if (menu && props.current.onMenuKey?.(event)) return true
      if (substituted && event.key === 'Backspace') return undo(view.state, view.dispatch)
      if (event.key !== 'Enter') return false
      if (!event.shiftKey && props.current.onSend) props.current.onSend(event.altKey)
      else view.dispatch(view.state.tr.insertText('\n').scrollIntoView())
      return true
    },
    handleDOMEvents: {
      compositionstart() {
        substituted = false
        props.current.onComposing?.(true)
        if (!menu) props.current.onActivity?.()
      },
      compositionupdate() {
        if (!menu) props.current.onActivity?.()
      },
      compositionend() {
        props.current.onComposing?.(false)
      },
      blur() { props.current.onBlur?.() },
      copy, cut: copy,
      paste(view, event) {
        const data = event.clipboardData
        if (!view.editable || !data) return false
        event.preventDefault()
        const parts = clipboardParts(data, !!props.current.onSearch, props.current.chatReferences)
        const files = transferFiles(data)
        if (files.length) props.current.onFiles?.(files, !!parts.length)
        if (parts.length) publish(insertParts(view.state, parts))
        return true
      },
      drop(_view, event) {
        // Let the enclosing form handle files, including images with a text fallback.
        return event.dataTransfer?.types.includes('Files')
      },
    },
  })

  const handle: ComposerEditorHandle = {
    dom,
    focus(options) {
      if (options) dom.focus(options)
      view.focus()
    },
    openMenu() {
      if (menu || !view.editable || !props.current.onSearch) return
      menu = {original: view.state, priority: 'default', trigger: ''}
      props.current.onSearch({priority: 'default', query: ''})
      view.focus()
    },
    closeMenu,
    insert(parts) {
      closeMenu(false)
      publish(insertParts(view.state, parts))
      view.focus()
    },
    append(text) {
      closeMenu(false)
      const end = view.state.doc.content.size
      const transaction = view.state.tr.insertText(end ? '\n' + text : text, end)
      transaction.setSelection(TextSelection.atEnd(transaction.doc))
      publish(separateEdit(view.state, transaction.scrollIntoView()))
      view.focus()
    },
  }

  return {
    handle,
    sync() {
      const content = composerFragment(props.current.parts)
      if (!(menu?.original ?? view.state).doc.content.eq(content)) {
        if (menu) closeMenu(false)
        substituted = false
        view.updateState(composerState(content))
        rememberSelection()
      }
      const editable = !props.current.readOnly
      if (view.editable !== editable) view.setProps({editable: () => editable})
    },
    destroy() {
      view.destroy()
    },
  }
}

export function ComposerEditor(props: Props) {
  const mount = useRef<HTMLDivElement>(null)
  const editor = useRef<ReturnType<typeof mountEditor>>(undefined)
  const latest = useRef(props)
  const [portals, setPortals] = useState<ReactPortal[]>([])
  useLayoutEffect(() => { latest.current = props })
  useLayoutEffect(() => {
    const instance = mountEditor(mount.current!, latest, setPortals)
    editor.current = instance
    return () => instance.destroy()
  }, [props.selectionRef])
  useLayoutEffect(() => editor.current?.sync(), [props.parts, props.readOnly])
  useImperativeHandle(props.ref, () => editor.current!.handle, [props.selectionRef])

  return <>
    <div ref={mount} className="composer-field" role="textbox" aria-multiline="true" tabIndex={0}
      aria-label={props.label} aria-readonly={props.readOnly || undefined} aria-invalid={props.invalid || undefined}
      aria-placeholder={props.placeholder} data-placeholder={props.placeholder} hidden={props.hidden} />
    {portals}
  </>
}
