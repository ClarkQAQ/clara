import type { useFileConversations } from './use-library-viewer'
import { useEffect, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { fileTypeLabel } from '../../documents/file-preview-types'
import { formatBytes } from '../../../shared/lib/format-bytes'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { roleLabel } from '../../sharing/share-target'
import { libraryTrail, nodeLabels, librarySourceLabels, unknownLibraryOwner, type LibraryNode } from '../library-nodes'

export function LibraryFileDetails({node, title, detailsLabel, skillSize, refs, refIssue, openChat, closeDetails}: {
  node: LibraryNode
  title: string
  detailsLabel: string
  skillSize?: number
  openChat: (id: string) => void
  closeDetails: () => void
} & ReturnType<typeof useFileConversations>) {
  const { timezone } = usePreferences()
  const detailsHeading = useRef<HTMLHeadingElement>(null)
  const [locationLabel, setLocationLabel] = useState('')
  useEffect(() => { detailsHeading.current?.focus({preventScroll: true}) }, [])
  useEffect(() => {
    const controller = new AbortController()
    setLocationLabel('')
    if (node.hidden) setLocationLabel('当前会话')
    else
      void libraryTrail(node.id, controller.signal, node)
        .then((trail) => {
          if (!controller.signal.aborted)
            setLocationLabel(['资料空间', ...trail.slice(0, -1).map((item) => item.name)].join(' / '))
        })
        .catch(() => {
          if (!controller.signal.aborted) setLocationLabel('无法读取位置')
        })
    return () => controller.abort()
  }, [node])
  return (
    <aside className="node-details" aria-labelledby="library-file-details">
      <header>
        <h2 ref={detailsHeading} id="library-file-details" tabIndex={-1}>{detailsLabel}</h2>
        <button className="icon" aria-label="关闭详情" onClick={closeDetails}>
          <X />
        </button>
      </header>
      <h3>{title}</h3>
      <p>{locationLabel}</p>
      <dl>
        {node.source && (
          <>
            <dt>来源</dt>
            <dd>{librarySourceLabels[node.source] || node.source}</dd>
          </>
        )}
        <dt>类型</dt>
        <dd>
          {node.kind === 'memory'
            ? '长期记忆'
            : node.kind === 'skill' ? nodeLabels.skill : fileTypeLabel(node.name, node.mime)}
        </dd>
        <dt>最近更新</dt>
        <dd>{formatAccountTime(node.modifiedAt, timezone)}</dd>
        <dt>创建时间</dt>
        <dd>{formatAccountTime(node.createdAt, timezone)}</dd>
        <dt>所有者</dt>
        <dd>{node.role === 'owner' && (!node.ownerName || node.ownerName === node.ownerId)
          ? '你' : node.ownerName || (!node.scope ? unknownLibraryOwner : '')}</dd>
        <dt>大小</dt>
        <dd>{node.kind==='skill' && skillSize===undefined?'…':formatBytes(BigInt(skillSize ?? node.size ?? 0))}</dd>
        <dt>你的权限</dt>
        <dd>{roleLabel[node.role] || node.role}</dd>
      </dl>
      <h3>引用此文件的会话</h3>
      {refIssue ? (
        <p role="alert">{refIssue}</p>
      ) : !refs ? (
        <p>正在读取…</p>
      ) : refs.length ? (
        refs.map((r) => (
          <button key={r.id} className="nav-row" onClick={() => openChat(r.id)}>
            {r.title || '会话'}
          </button>
        ))
      ) : (
        <p>暂无引用</p>
      )}
    </aside>
  )
}
