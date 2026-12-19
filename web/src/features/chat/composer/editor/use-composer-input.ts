import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import type { ModelPickerHandle } from '../models/model-picker'
import type { KnowledgeSelection } from '../../../knowledge/knowledge-api'
import type { ComposerEditorHandle } from './composer-editor'
import type { ComposerSearch } from './composer-editor-state'
import type { InlinePart } from './composer-content'
import type { ComposerActionsHandle } from '../actions/composer-actions'
import type { ComposerProps } from '../composer-props'

export function useComposerInput(props: ComposerProps, hideComposer: boolean, projectReady: boolean) {
  const {draft: composerDraft, pageActive = true, focusRequest, onActionsOpenChange, suspended, questionOpen} = props
  const input = useRef<ComposerEditorHandle>(null)
  const composing = useRef(false)
  const uploader = useRef<HTMLInputElement>(null)
  const [actionSearch, setActionSearch] = useState<ComposerSearch>()
  const addMenu = actionSearch !== undefined
  const actions = useRef<ComposerActionsHandle>(null)
  const modelPicker = useRef<ModelPickerHandle>(null)
  const [filePicker, setFilePicker] = useState(false)
  const pickedParts = useRef<InlinePart[]>(undefined)
  useLayoutEffect(() => {
    if (filePicker || !pickedParts.current) return
    if (pickedParts.current.length) input.current?.insert(pickedParts.current)
    else input.current?.focus({preventScroll: true})
    pickedParts.current = undefined
  }, [filePicker])
  useLayoutEffect(() => {
    if (!pageActive || !composerDraft.restoreFocus || !input.current) return
    composerDraft.restoreFocus = false
    input.current.focus({preventScroll: true})
  }, [composerDraft, pageActive])
  const composer = useRef<HTMLFormElement>(null)
  const dismissFromEffect = useEffectEvent(() => dismissActions())
  useLayoutEffect(() => {
    if (focusRequest) input.current?.focus()
  }, [focusRequest])
  useLayoutEffect(() => {
    onActionsOpenChange?.(addMenu)
  }, [addMenu, onActionsOpenChange])
  useEffect(() => () => onActionsOpenChange?.(false), [onActionsOpenChange])
  useEffect(() => {
    if (!addMenu) return
    function outside(event: PointerEvent) {
      const target = event.target
      if ((target instanceof Node && input.current?.dom.contains(target)) || (target instanceof Element && composer.current?.contains(target) && target.closest('.composer-actions, .add-anchor'))) return
      dismissFromEffect()
    }
    function escape(event: KeyboardEvent) {
      if (event.key === 'Escape' && !event.isComposing && !composing.current) dismissFromEffect()
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [addMenu])
  useEffect(() => {
    if (suspended || hideComposer || !pageActive) dismissFromEffect()
  }, [suspended, hideComposer, pageActive])
  useEffect(() => {
    if (!projectReady || suspended || questionOpen) setFilePicker(false)
  }, [projectReady, suspended, questionOpen])

  function closeActions() {
    input.current?.closeMenu(false)
    input.current?.focus()
  }
  function dismissActions() {
    input.current?.closeMenu(true)
    setActionSearch(undefined)
  }
  function pickKnowledge(reference: KnowledgeSelection) {
    input.current?.insert([{case: 'wiki', value: reference}])
  }

  return {
    input, composing, uploader, actionSearch, setActionSearch, addMenu, actions, modelPicker, composer,
    filePicker, setFilePicker, pickedParts, closeActions, dismissActions, pickKnowledge,
  }
}
