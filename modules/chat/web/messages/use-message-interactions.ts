import { useEffect, useLayoutEffect, useState } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import type { ChatMessage } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { useMessageSpeech } from './speech/message-speech'
import { rememberClaraReaction } from '@clara/personal-agent/web/reactions/reaction-catalog'
import { useClaraReceipts } from '@clara/personal-agent/web/clara-receipts'
import type { useTimeline } from '../timeline/use-timeline'
import type { ChatProps } from '../chat-props'

export function useMessageInteractions(props: ChatProps, timeline: ReturnType<typeof useTimeline>, messages: ChatMessage[]) {
  const {conversation, visible, chatOpen, speechCache, report} = props
  const {online, connectionEpoch, turns, events, queue, mergeReactions} = timeline
  const { receipts, startSend } = useClaraReceipts(conversation.clara && visible && online, connectionEpoch, messages, turns, queue)
  const [reactionMenu, setReactionMenu] = useState<string>()
  const [pendingReactions, setPendingReactions] = useState<ReadonlySet<string>>(new Set())
  useEffect(() => {
    if (!visible || !online) setReactionMenu(undefined)
  }, [visible, online])
  const {enabled: speechEnabled, active: activeSpeech, toggle: toggleSpeech, stop: stopSpeech} =
    useMessageSpeech(conversation.id, speechCache, report, chatOpen)
  const speakingMessageId = activeSpeech?.messageId
  useLayoutEffect(() => {
    if (!speakingMessageId) return
    const present = messages.some(message => message.id === speakingMessageId) ||
      events.some(event => event.questionMessage?.id === speakingMessageId)
    if (!chatOpen || !present) stopSpeech()
  }, [chatOpen, events, messages, speakingMessageId, stopSpeech])

  async function selectReaction(messageId: string, emoji: string) {
    if (!online || conversation.locked || pendingReactions.has(messageId)) return
    setPendingReactions(previous => new Set(previous).add(messageId))
    try {
      const result = await api.setClaraMessageReaction({id: conversation.id, messageId, emoji})
      if (result.state) {
        mergeReactions([result.state])
        if (result.state.userEmoji) rememberClaraReaction(conversation.id, result.state.userEmoji)
      }
    } catch (reason) {
      report(reason)
    } finally {
      setPendingReactions(previous => {
        const pending = new Set(previous)
        pending.delete(messageId)
        return pending
      })
    }
  }

  return {
    receipts, startSend, reactionMenu, setReactionMenu, pendingReactions, selectReaction,
    speechEnabled, activeSpeech, toggleSpeech, speakingMessageId,
  }
}
