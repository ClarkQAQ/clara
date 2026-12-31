import { t } from '../../../web/src/shared/i18n'
import { api } from '../../../web/src/shared/api/api'
import type { ConfirmActionOptions } from '../../../web/src/shared/ui/dialog'
import { useComposerDrafts } from './composer/home-composer-draft'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import type { Conversation } from '../../../web/src/rpc/cloud/v1/conversations_pb'

export function useDeleteConversationConfirmation() {
  const {deleteConversationFiles, setDeleteConversationFiles} = usePreferences()
  const drafts = useComposerDrafts()
  return (conversation: Conversation, removed: () => void): ConfirmActionOptions => ({
    title: t('chat.delete.title'),
    description: t('chat.delete.warning', { title: conversation.title }),
    label: t('chat.menu.delete'),
    danger: true,
    checkbox: {
      label: t('chat.delete.files'),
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
