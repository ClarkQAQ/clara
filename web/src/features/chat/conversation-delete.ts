import { api } from '../../shared/api/api'
import type { ConfirmActionOptions } from '../../shared/ui/dialog'
import { useComposerDrafts } from './composer/home-composer-draft'
import { usePreferences } from '../../shared/preferences/preferences-context'
import type { Conversation } from '../../rpc/cloud/v1/conversations_pb'

export function useDeleteConversationConfirmation() {
  const {deleteConversationFiles, setDeleteConversationFiles} = usePreferences()
  const drafts = useComposerDrafts()
  return (conversation: Conversation, removed: () => void): ConfirmActionOptions => ({
    title: '永久删除聊天',
    description: `「${conversation.title}」及其聊天记录将被永久删除。`,
    label: '永久删除',
    danger: true,
    checkbox: {
      label: '同时将此对话的收发文件和语音移到回收站',
      checked: deleteConversationFiles,
    },
    run: async checked => {
      await api.deleteConversation({id: conversation.id, deleteFiles: checked})
      drafts.conversation(conversation.id).clear()
      setDeleteConversationFiles(checked)
      removed()
    },
  })
}
