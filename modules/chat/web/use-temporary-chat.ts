import { webTimeouts } from '../../../web/src/shared/api/timeouts'
import { t } from '../../../web/src/shared/i18n'
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api } from '../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import type { Conversation } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import { ComposerDraft, useComposerDrafts } from './composer/home-composer-draft'

type TemporaryPersonalizationChoice = {enabled: boolean; locked: boolean}
type TemporaryChat = { id?: string; saving?: Promise<Conversation>; personalization: TemporaryPersonalizationChoice }

export function discardTemporary(id: string) {
  return api.discardTemporaryConversation({id}, {timeoutMs: webTimeouts.http_timeout}).then(() => {}, () => {})
}

export function useTemporaryChat(navigationVersion: React.RefObject<number>, setHomeDraft: React.Dispatch<React.SetStateAction<number>>,
  onSaved: (id: string, saved: Conversation) => void) {
  const report = useErrorReporter()
  const drafts = useComposerDrafts()
  const [temporaryPersonalization, setTemporaryPersonalization] = useState<TemporaryPersonalizationChoice>()
  const temporaryMode = !!temporaryPersonalization
  const [temporaryChat, setTemporaryChat] = useState<Conversation>()
  const [savingTemporary, setSavingTemporary] = useState(false)
  const temporaryDraft = useMemo(() => new ComposerDraft(), [temporaryMode])
  const temporary = useRef<TemporaryChat>(undefined)

  const endTemporary = useCallback((pageExit = false) => {
    const session = temporary.current
    if (!session) return
    temporary.current = undefined
    setTemporaryPersonalization(undefined)
    setTemporaryChat(undefined)
    setSavingTemporary(false)
    const id = session.id
    if (!id) return
    if (session.saving) return pageExit ? undefined : session.saving.then(() => {}, () => discardTemporary(id))
    return discardTemporary(id)
  }, [])

  useEffect(() => {
    const pageHide = () => {
      if (!temporary.current) return
      navigationVersion.current++
      void endTemporary(true)
      setHomeDraft(value => value + 1)
    }
    window.addEventListener('pagehide', pageHide)
    return () => window.removeEventListener('pagehide', pageHide)
  }, [endTemporary])

  function startTemporary() {
    const personalization = {enabled: true, locked: false}
    temporary.current = {personalization}
    setTemporaryPersonalization(personalization)
  }

  function selectTemporaryPersonalization(enabled: boolean) {
    const session = temporary.current
    if (!session || session.personalization.locked || session.personalization.enabled === enabled) return
    session.personalization = {enabled, locked: false}
    setTemporaryPersonalization(session.personalization)
  }

  async function saveTemporary() {
    const session = temporary.current
    if (!session?.id || session.saving) return
    const id = session.id
    setSavingTemporary(true)
    const saving = api.saveTemporaryConversation({id}).then(result => {
      if (!result.conversation) throw new DisplayError(() => t('chat.temporary.saveFailed'))
      return result.conversation
    })
    session.saving = saving
    try {
      const saved = await saving
      if (temporary.current === session) {
        if (!temporaryDraft.empty) drafts.conversation(id).edit(temporaryDraft.getSnapshot())
        temporary.current = undefined
        onSaved(id, saved)
        setTemporaryChat(undefined)
        setTemporaryPersonalization(undefined)
      }
    } catch (reason) {
      if (temporary.current === session) report(reason)
    } finally {
      if (temporary.current === session || !temporary.current) setSavingTemporary(false)
      session.saving = undefined
    }
  }

  return {
    temporary, temporaryChat, setTemporaryChat, temporaryPersonalization, setTemporaryPersonalization,
    temporaryMode, temporaryDraft, savingTemporary, startTemporary, endTemporary,
    selectTemporaryPersonalization, saveTemporary,
  }
}
