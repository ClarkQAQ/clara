import { t } from '../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../../../web/src/shared/api/api'
import type { ConfirmActionOptions } from '../../../web/src/shared/ui/dialog'
import type { Channel } from '../../../web/src/rpc/cloud/v1/integrations_pb'
import { ClaraAction, type ChatMessage } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import { useDeleteConversationConfirmation } from './conversation-delete'
import type { useTimeline } from './timeline/use-timeline'
import type { ChatProps } from './chat-props'

export function useChatMenu(props: ChatProps, timeline: ReturnType<typeof useTimeline>) {
  const {conversation, pageActive, draft: composerDraft, report} = props
  const {refreshTimeline} = timeline
  const personalAgentDetails = useRef<HTMLButtonElement>(null)
  const [panel, setPanel] = useState<false | true | 'activity'>(false)
  const activityButton = useRef<HTMLButtonElement>(null)
  const [contactPlatform, setContactPlatform] = useState<string>()
  const [menu, setMenu] = useState(false)
  const chatOptions = useRef<HTMLButtonElement>(null)
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const deleteConversation = useDeleteConversationConfirmation()
  const [contextOpen, setContextOpen] = useState(false)
  useEffect(() => {
    if (!pageActive) {
      setConfirmation(undefined)
      setContextOpen(false)
    }
  }, [pageActive])
  const [channels, setChannels] = useState<Channel[]>([])
  const [rename, setRename] = useState(false)
  const [customize,setCustomize]=useState(false)
  const [locking, setLocking] = useState(false)

  useEffect(() => {
    if (panel === true) {
      void api.listChannels({}).then(value => setChannels(value.channels)).catch(report)
    }
  }, [panel])

  useEffect(() => {
    if (!panel) return
    function outside(event: PointerEvent) {
      const target = event.target as Element
      if (!target.closest('.floating-actions, dialog, [role="menu"]')) setPanel(false)
    }
    function escape(event: KeyboardEvent) {
      if (event.key === 'Escape' && !document.querySelector('dialog[open], [role="menu"]')) {
        setPanel(false)
        const opener = panel === 'activity' ? activityButton : personalAgentDetails
        opener.current?.focus()
      }
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [panel])

  async function archive() {
    try { await api.updateConversation({id:conversation.id, archived:!conversation.archived}); setMenu(false) } catch (reason) {report(reason)}
  }

  function requestConfirmation(action: ConfirmActionOptions, trigger: HTMLElement | null) {
    trigger?.focus({preventScroll: true})
    setConfirmation(action)
  }

  function confirmFromMenu(action: ConfirmActionOptions) {
    setMenu(false)
    requestConfirmation(action, chatOptions.current)
  }

  function retryDelivery(turnId: string, trigger: HTMLButtonElement, message?: ChatMessage, confirm = false) {
    const batch = message?.interruption
    const input = {id: conversation.id, turnId, messageId: message?.id, batchId: batch?.batchId, revision: batch?.revision}
    requestConfirmation({
      title: confirm ? t('chat.delivery.confirm') : message ? t('chat.commands.resend') : t('chat.run.resendReply'),
      description: confirm ? t('chat.delivery.confirmAll') : message ? t('chat.commands.checkMessage') : t('chat.commands.checkReply'),
      label: confirm ? t('chat.delivery.received') : t('chat.delivery.retry'),
      run: async () => {
        try {
          if (confirm) await api.confirmChannelDelivery(input)
          else await api.retryChannelDelivery(input)
        } catch (reason) {
          if (ConnectError.from(reason).code === Code.Aborted) setConfirmation(undefined)
          throw reason
        } finally {
          void refreshTimeline()
        }
      },
    }, trigger)
  }

  async function toggleLock() {
    if (locking) return
    setLocking(true)
    try {
      await api.setConversationLocked({id:conversation.id, locked:!conversation.locked})
      setMenu(false)
    } catch (reason) {
      report(reason)
    } finally {
      setLocking(false)
    }
  }

  async function control(action:ClaraAction) {
    await api.controlClara({id: conversation.id, action})
    setMenu(false)
    if (action === ClaraAction.CLEAR_MESSAGES) {
      composerDraft.clearQuote()
      void refreshTimeline()
    }
  }

  function openContext() {
    setMenu(false)
    setContextOpen(true)
  }

  return {
    panel, setPanel, activityButton, personalAgentDetails, menu, setMenu, chatOptions, confirmFromMenu,
    contextOpen, openContext, setContextOpen, confirmation, requestConfirmation, setConfirmation,
    contactPlatform, setContactPlatform, channels, setChannels, rename, setRename, customize, setCustomize,
    locking, toggleLock, control, archive, deleteConversation, retryDelivery,
  }
}
