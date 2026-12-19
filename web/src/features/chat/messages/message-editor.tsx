import React, { useLayoutEffect, useRef, useState } from 'react'
import { ComposerEditor, type ComposerEditorHandle } from '../composer/editor/composer-editor'
import { type ComposerSearch } from '../composer/editor/composer-editor-state'
import { inlineText, referenceError, skillPart, type InlinePart } from '../composer/editor/composer-content'
import { InlineNavigation } from './inline-reference'
import { ComposerActions, type ComposerActionsHandle } from '../composer/actions/composer-actions'
import { ComposerEnvironment } from '../composer/composer-environment'

export type MessageEdit = {
  initialParts: InlinePart[]
  hasAttachments: boolean
  correction: boolean
  active: boolean
  busy: boolean
  blocked: boolean
  start?: () => void
  cancel: () => void
  submit: (parts: InlinePart[]) => Promise<string | undefined>
}

export function MessageEditor({edit, quote, cancel}: {edit: MessageEdit; quote?: React.ReactNode; cancel: () => void}) {
  const {temporary, conversationId} = React.useContext(ComposerEnvironment)
  const [parts, setParts] = useState(edit.initialParts)
  const [deviceError, setDeviceError] = useState<string>()
  const [search, setSearch] = useState<ComposerSearch>()
  const input = useRef<ComposerEditorHandle>(null)
  const actions = useRef<ComposerActionsHandle>(null)
  const draft = inlineText(parts).trim()
  const tooLong = new TextEncoder().encode(draft).length > 65536
  const refError = referenceError(parts)
  const canSubmit = !edit.blocked && !search && !tooLong && !refError && (!!draft || edit.hasAttachments)
  useLayoutEffect(() => input.current?.focus({preventScroll: true}), [])
  return <form className="message-editor" onSubmit={event => {
    event.preventDefault()
    if (canSubmit) void edit.submit(parts).then(setDeviceError)
  }} onKeyDown={event => {
    if (event.key === 'Escape' && !event.defaultPrevented && !event.nativeEvent.isComposing && !edit.busy) {
      event.preventDefault()
      event.stopPropagation()
      cancel()
    }
  }}>
    {quote}
    <InlineNavigation value={{newTab: true}}>
      <ComposerEditor ref={input} label="编辑消息" invalid={tooLong || !!refError} readOnly={edit.busy}
        parts={parts} onChange={value => {setParts(value); setDeviceError(undefined)}} onSearch={setSearch} knowledgeEnabled chatReferences={!temporary}
        onBlur={() => input.current?.closeMenu(true)} onMenuKey={event => actions.current?.keyDown(event) ?? false} />
    </InlineNavigation>
    {search && <ComposerActions ref={actions} priority={search.priority} query={search.query} input={input.current?.dom ?? null}
      close={() => input.current?.closeMenu(false)} dismiss={() => input.current?.closeMenu(true)}
      uploadsDisabled pick={skill => input.current?.insert([skillPart(skill)])}
      pickDevice={value => input.current?.insert([{case: 'device', value}])}
      excludeConversationId={conversationId} pickChat={temporary ? undefined : value => input.current?.insert([{case: 'chat', value}])}
      pickKnowledge={value => input.current?.insert([{case: 'wiki', value}])} />}
    {refError && <span className="error" role="status">{refError}</span>}
    {deviceError && <span className="error" role="alert">{deviceError}</span>}
    {tooLong && <span className="error" role="status">消息超过长度限制。</span>}
    <div className="message-editor-actions">
      <button className="chip" type="button" disabled={edit.busy} onClick={cancel}>取消</button>
      <button className="primary" type="submit" disabled={!canSubmit}>
        {edit.busy ? '正在发送…' : edit.correction ? '发送修正' : '发送'}
      </button>
    </div>
  </form>
}
