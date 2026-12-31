import { t } from '../../../web/src/shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { ConfirmAction } from '../../../web/src/shared/ui/dialog'
import { notifyLibraryChanged, type LibraryNode } from './library-nodes'
import { StorageShareDialog } from '@clara/sharing/web/storage-members'
import { storageApi } from '@clara/sharing/web/storage-sharing-data'

export function libraryShareLabel(node?: LibraryNode) {
  if (node?.shareTargetId && node.role === 'owner') return t('knowledge.share')
}

export function LibraryShareDialog({node, close}: {node: LibraryNode; close: () => void}) {
  return <StorageShareDialog target={{entryId:node.id, kind:node.kind, name:node.name}} close={close} />
}

export function RemoveLibraryShareDialog({ accountId, entryId, name, close, removed }: {
  accountId: string; entryId: string; name: string; close: () => void; removed?: () => void
}) {
  return <ConfirmAction close={close} action={{
    title: t('library.removeShare'),
    description: t('library.removeShareWarning', { name }),
    label: t('library.removeShare'),
    danger: true,
    run: async () => {
      try {
        await storageApi.removeStorageMember({ entryId, accountId })
      } catch (err) {
        if (ConnectError.from(err).code !== Code.NotFound) throw err
      }
      notifyLibraryChanged()
      removed?.()
    },
  }} />
}
