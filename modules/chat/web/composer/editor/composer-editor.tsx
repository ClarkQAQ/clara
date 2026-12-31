import { useImperativeHandle, useLayoutEffect, useRef, useState, type ReactPortal, type Ref } from 'react'
import { t } from '../../../../../web/src/shared/i18n'
import { type InlinePart } from './composer-content'
import { type ComposerRange, type ComposerSearch } from './composer-editor-state'
import 'prosemirror-view/style/prosemirror.css'
import './composer-editor.css'
import { mountEditor } from './mount-editor'

export type ComposerEditorHandle = {
  dom: HTMLElement
  focus: (options?: FocusOptions) => void
  openMenu: () => void
  closeMenu: (keepText: boolean) => void
  selection: () => ComposerRange
  insert: (parts: InlinePart[], range?: ComposerRange) => void
  append: (text: string) => void
}

export type ComposerEditorProps = {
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
  suggestion?: string
  predicting?: boolean
  onDismissSuggestion?: () => void
  smartPunctuation?: boolean
  knowledgeEnabled?: boolean
  chatReferences?: boolean
  selectionRef?: {current: ComposerRange | undefined}
}

export function ComposerEditor(props: ComposerEditorProps) {
  const mount = useRef<HTMLDivElement>(null)
  const editor = useRef<ReturnType<typeof mountEditor>>(undefined)
  const latest = useRef(props)
  const [suffix, setSuffix] = useState('')
  const [portals, setPortals] = useState<ReactPortal[]>([])
  useLayoutEffect(() => { latest.current = props })
  useLayoutEffect(() => {
    const instance = mountEditor(mount.current!, latest, setPortals, setSuffix)
    editor.current = instance
    return () => instance.destroy()
  }, [props.selectionRef])
  useLayoutEffect(() => editor.current?.sync(), [props.parts, props.readOnly, props.suggestion, props.selectionRef])
  useImperativeHandle(props.ref, () => editor.current!.handle, [props.selectionRef])

  return <>
    <div className="composer-field" hidden={props.hidden}>
      <div ref={mount} className="composer-text" role="textbox" aria-multiline="true" tabIndex={0}
        aria-label={props.label} aria-readonly={props.readOnly || undefined} aria-invalid={props.invalid || undefined}
        aria-placeholder={props.suggestion ?? props.placeholder} data-placeholder={props.placeholder}
        data-predicting={props.predicting || undefined} />
      {suffix && <div className="composer-suggestion" data-prefix={props.suggestion?.slice(0, -suffix.length)}>
        <span aria-hidden="true">{suffix}</span>
        <button type="button" tabIndex={-1} aria-label={t('chat.composer.acceptSuggestion', {text: suffix})}
          aria-keyshortcuts="Tab" onMouseDown={event => event.preventDefault()}
          onClick={() => editor.current?.acceptSuggestion()}>Tab</button>
      </div>}
    </div>
    {portals}
  </>
}
