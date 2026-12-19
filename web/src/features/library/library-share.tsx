import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useState } from 'react'
import { ConfirmAction, Dialog } from '../../shared/ui/dialog'
import { errorMessage } from '../../shared/errors/errors'
import { MembersDialog } from '../knowledge/space-members'
import { libraryJSON, notifyLibraryChanged, type LibraryNode } from './library-nodes'
import { StorageShareDialog } from '../sharing/storage-members'
import { storageApi } from '../sharing/storage-sharing-data'

export function libraryShareLabel(node?: LibraryNode) {
  if (!node?.shareTargetId || node.kind === 'skill') return
  if (node.scope === 'knowledge' && node.kind !== 'space') return '分享所属空间'
  if (node.packId && node.packId !== node.id) return
  return '分享'
}

export function LibraryShareDialog({ node, close }: { node: LibraryNode; close: () => void }) {
  const { scope, shareTargetId } = node
  const title = libraryShareLabel(node)
  const [target, setTarget] = useState<LibraryNode>()
  const [issue, setIssue] = useState('')
  useEffect(() => {
    if (!title || !shareTargetId) return
    const controller = new AbortController()
    const query: Record<string, string> =
      scope === 'knowledge' ? { spaceId: shareTargetId } : { id: shareTargetId }
    void libraryJSON<LibraryNode>('entry', query, { signal: controller.signal })
      .then((value) => {
        if (!controller.signal.aborted) setTarget(value)
      })
      .catch((e) => {
        if (!controller.signal.aborted) setIssue(errorMessage(e))
      })
    return () => controller.abort()
  }, [scope, shareTargetId, title])
  if (!title || !shareTargetId) return null
  if (!target)
    return (
      <Dialog title={title} close={close}>
        <p role="status">{issue || '正在读取…'}</p>
      </Dialog>
    )
  if (scope === 'knowledge')
    return <MembersDialog space={{ id: shareTargetId, name: target.name, role: target.role }} close={close} />
  return <StorageShareDialog target={{ entryId: target.id, kind: target.kind, name: target.name }} close={close} />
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
