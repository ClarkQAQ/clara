import React, { useEffect, useEffectEvent, useLayoutEffect, useRef } from 'react'
import type { ComposerRange } from '../editor/composer-editor-state'
import { textParts } from '../editor/composer-content'
import { useDictation } from './use-dictation'
import type { useComposerInput } from '../editor/use-composer-input'
import type { ComposerProps } from '../composer-props'

export function useComposerSpeech({report}: ComposerProps, controls: ReturnType<typeof useComposerInput>,
  dictationActive: boolean, enabled: boolean, sendLock: React.RefObject<boolean>,
  actionLock: React.RefObject<boolean>, send: () => Promise<void>) {
  const {input, composing, modelPicker} = controls
  const selection = useRef<{send: boolean; range: ComposerRange}>(undefined)
  const dictation = useDictation({
    active: dictationActive, report,
    onResult(text, send) {
      if (!selection.current) return
      input.current?.insert(textParts(text), selection.current.range)
      selection.current.send = send
    },
  })
  const dictating = dictation.phase !== 'idle'
  const canDictate = dictationActive && enabled && !dictating

  function startDictation() {
    const field = input.current
    if (!field || !canDictate || composing.current || sendLock.current || actionLock.current) return
    modelPicker.current?.close()
    selection.current = {send: false, range: field.selection()}
    field.dom.blur()
    dictation.start()
  }
  const dictationShortcut = useEffectEvent((event: KeyboardEvent) => {
    const escape = event.key === 'Escape' && dictating
    const start = canDictate && event.ctrlKey && event.shiftKey && !event.metaKey && !event.altKey && event.code === 'KeyD'
    if (!escape && !start) return
    if (event.defaultPrevented || event.isComposing || composing.current || event.repeat ||
      document.querySelector('dialog[open], [role="menu"]')) return
    if (escape) {
      event.preventDefault()
      event.stopPropagation()
      if (dictation.phase === 'starting') dictation.cancel()
      else dictation.finish(false)
      return
    }
    if (event.target !== input.current?.dom && event.target instanceof HTMLElement &&
      (event.target.isContentEditable || event.target.matches('input, textarea, select'))) return
    event.preventDefault()
    startDictation()
  })
  useEffect(() => {
    if (!dictationActive) return
    window.addEventListener('keydown', dictationShortcut, true)
    return () => window.removeEventListener('keydown', dictationShortcut, true)
  }, [dictationActive])
  const sendDictation = useEffectEvent(() => void send())
  useLayoutEffect(() => {
    if (dictating || !selection.current) return
    const {send} = selection.current
    selection.current = undefined
    if (!dictationActive) return
    input.current?.focus({preventScroll: true})
    if (send) sendDictation()
  }, [dictating, dictationActive])

  return {dictation, dictating, canDictate, startDictation}
}
