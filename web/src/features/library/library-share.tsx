import { Code, ConnectError } from '@connectrpc/connect'
import { ConfirmAction } from '../../shared/ui/dialog'
import { notifyLibraryChanged, type LibraryNode } from './library-nodes'
import { StorageShareDialog } from '../sharing/storage-members'
import { storageApi } from '../sharing/storage-sharing-data'

export function libraryShareLabel(node?: LibraryNode) {
  if (node?.shareTargetId && node.role === 'owner') return '分享'
}

export function LibraryShareDialog({node, close}: {node: LibraryNode; close: () => void}) {
  return <StorageShareDialog target={{entryId:node.id, kind:node.kind, name:node.name}} close={close} />
}

export function RemoveLibraryShareDialog({ accountId, entryId, name, close, removed }: {
  accountId: string; entryId: string; name: string; close: () => void; removed?: () => void
}) {
  return <ConfirmAction close={close} action={{
    title: '移除共享',
    description: `移除「${name}」后，你将失去通过此共享获得的访问权限。`,
    label: '移除共享',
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
