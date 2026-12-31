import { t } from '../../../../web/src/shared/i18n'
import type { useFileConversations } from './use-library-viewer'
import { useEffect, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { fileTypeLabel } from '@clara/documents/web/file-preview-types'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { roleLabel } from '@clara/sharing/web/share-target'
import { libraryTrail, nodeLabels, librarySourceLabels, type LibraryNode } from '../library-nodes'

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
  const [folders, setFolders] = useState<string[] | null>()
  const locationLabel = node.hidden ? t('library.currentChat') : folders === null ? t('library.locationError')
    : folders ? [t('app.library'), ...folders].join(' / ') : ''
  useEffect(() => { detailsHeading.current?.focus({preventScroll: true}) }, [])
  useEffect(() => {
    const controller = new AbortController()
    setFolders(undefined)
    if (!node.hidden)
      void libraryTrail(node.id, controller.signal, node)
        .then((trail) => {
          if (!controller.signal.aborted)
            setFolders(trail.slice(0, -1).map(item => item.name))
        })
        .catch(() => {
          if (!controller.signal.aborted) setFolders(null)
        })
    return () => controller.abort()
  }, [node])
  return (
    <aside className="node-details" aria-labelledby="library-file-details">
      <header>
        <h2 ref={detailsHeading} id="library-file-details" tabIndex={-1}>{detailsLabel}</h2>
        <button className="icon" aria-label={t('library.closeDetails')} onClick={closeDetails}>
          <X />
        </button>
      </header>
      <h3>{title}</h3>
      <p>{locationLabel}</p>
      <dl>
        {node.source && (
          <>
            <dt>{t('library.source')}</dt>
            <dd>{librarySourceLabels[node.source] || node.source}</dd>
          </>
        )}
        <dt>{t('library.type')}</dt>
        <dd>
          {node.kind === 'memory'
            ? t('library.memory')
            : node.kind === 'skill' ? nodeLabels.skill : fileTypeLabel(node.name, node.mime)}
        </dd>
        <dt>{t('library.updated')}</dt>
        <dd>{formatAccountTime(node.modifiedAt, timezone)}</dd>
        <dt>{t('common.createdAt')}</dt>
        <dd>{formatAccountTime(node.createdAt, timezone)}</dd>
        <dt>{t('library.owner')}</dt>
        <dd>{node.ownerName || t('library.unknownOwner')}</dd>
        <dt>{t('library.size')}</dt>
        <dd>{node.kind==='skill' && skillSize===undefined?'…':formatBytes(BigInt(skillSize ?? node.size ?? 0))}</dd>
        <dt>{t('library.permission')}</dt>
        <dd>{roleLabel[node.role] || node.role}</dd>
      </dl>
      <h3>{t('library.references')}</h3>
      {refIssue ? (
        <p role="alert">{refIssue}</p>
      ) : !refs ? (
        <p>{t('common.loading')}</p>
      ) : refs.length ? (
        refs.map((r) => (
          <button key={r.id} className="nav-row" onClick={() => openChat(r.id)}>
            {r.title || t('library.chat')}
          </button>
        ))
      ) : (
        <p>{t('library.noReferences')}</p>
      )}
    </aside>
  )
}
