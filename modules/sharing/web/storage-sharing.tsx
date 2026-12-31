import { t } from '../../../web/src/shared/i18n'
import { LibraryBrowser } from '@clara/storage/web/library-browser'
import { storageKindLabel } from './share-target'
import type { NavigateKnowledge } from '@clara/knowledge/web/knowledge-route'
import type { ComposerLibrarySelection } from '@clara/chat/web/composer/attachments/composer-library'
import { SharedFileActions } from './shared-file-actions'
import { openLibraryFile } from '@clara/storage/web/library-nodes'
import { LibraryName } from '@clara/storage/web/library-name'
import { useState, type ReactNode } from 'react'
import { Unlink2 } from 'lucide-react'
import { RemoveLibraryShareDialog } from '@clara/storage/web/library-share'
import { UsersIcon } from '../../../web/src/shared/ui/openai-icons'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'
import type { StorageShare } from '../../../web/src/rpc/cloud/v1/account_storage_pb'
import { roleLabel, storageKindIcon } from './share-target'
import { storageApi, useStorageWatch } from './storage-sharing-data'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { WorkspaceBreadcrumbs, WorkspacePageHeader } from '../../../web/src/shared/ui/workspace-page'

function shareDetails(entry: StorageShare) {
  const ownerName = entry.ownerName || t('library.unknownOwner')
  return [storageKindLabel(entry.kind),ownerName,roleLabel[entry.role]].filter(Boolean).join(' · ')
}

type SharedCrumb = {id:string; label:string; open?:() => void}
type SharedNavigation = {returnToLibrary:() => void; returnToShared:() => void}

function SharedBreadcrumbs({returnToLibrary, returnToShared, trail = []}: SharedNavigation & {trail?:SharedCrumb[]}) {
  return <WorkspaceBreadcrumbs items={[
    {id:'library', label:t('app.library'), open:returnToLibrary},
    {id:'shared', label:t('sharing.sharedWithMe'), open:returnToShared},
    ...trail,
  ].map(({id, label, open}) => ({
    id, label, renderLink:open ? (text:ReactNode) => <button type="button" onClick={open}>{text}</button> : undefined,
  }))} />
}

export function SharedStoragePage({accountId, entryId, openEntry, returnToLibrary, navigate, startChat}: {
  navigate: NavigateKnowledge
  startChat: (selection: ComposerLibrarySelection) => void
  accountId: string; entryId?: string; openEntry: (entryId?: string) => void; returnToLibrary: () => void
}) {
  const shares = usePanel(signal => storageApi.listSharedStorage({}, {signal}))
  const [leavingShare, setLeavingShare] = useState<StorageShare>()
  const refresh = shares.refresh
  useStorageWatch(undefined,refresh)

  function openResource(entry: StorageShare) {
    if (entry.kind === 'page') navigate({pageId: entry.entryId})
    else if (entry.kind === 'skill' || entry.kind === 'memory') openLibraryFile(entry.entryId)
    else openEntry(entry.entryId)
  }
  const entries = shares.data?.entries ?? []
  const selected = entries.find(entry => entry.entryId === entryId)
  const returnToShared = () => openEntry()
  const navigation = {returnToLibrary, returnToShared}
  const shared = shares.error ? undefined : selected
  useStorageWatch(shared?.entryId, refresh, shared?.kind === 'file')
  const breadcrumbs = <SharedBreadcrumbs {...navigation} trail={entryId ? [{id:entryId, label:shared?.name || t('sharing.sharedItems')}] : undefined} />
  if (shared?.kind === 'folder') return <LibraryBrowser key={shared.entryId} accountId={accountId} initialFolder={shared.entryId}
    navigate={navigate} trash={() => navigate({view:'trash'})} openShared={returnToShared} startChat={startChat} />

  return <section className="library-page library-managed workspace-page">
      {breadcrumbs}
      <WorkspacePageHeader heading={<h1>{shared?.name || t('sharing.sharedWithMe')}</h1>} actions={shared && (shared.kind === 'file' ? <SharedFileActions entry={shared} /> :
        <button className="chip" onClick={() => openResource(shared)}>{t('common.open')}</button>)} />
      {shared && <p className="subtle library-shared-description">{shareDetails(shared)}</p>}
    <PanelStatus {...shares} refresh={() => void refresh()} />
    {entryId && !shares.busy && !shares.error && !selected && <p role="status">{t('sharing.missing')}</p>}
    {!entryId && !shares.error && entries.length > 0 && <ul className="library-managed-list" aria-label={t('sharing.sharedItems')}>{entries.map(entry => {
      const Icon = storageKindIcon(entry.kind)
      return <li className="library-managed-row" key={entry.entryId}>
        <button type="button" className="library-open" onClick={() => openResource(entry)}>
          <span className="library-file-icon"><Icon /></span>
          <span className="library-managed-name">
            <strong><LibraryName name={entry.name} sharing={entry.kind === 'folder' ? 'incoming' : undefined} /></strong>
            <small>{shareDetails(entry)}</small>
          </span>
        </button>
        {entry.kind === 'file' && <SharedFileActions entry={entry} />}
        <TooltipButton type="button" className="icon" label={t('sharing.removeShare', { name: entry.name })}
          tooltip={t('library.removeShare')} onClick={event => {
            event.currentTarget.focus({preventScroll: true})
            setLeavingShare(entry)
          }}><Unlink2 aria-hidden="true" /></TooltipButton>
      </li>
    })}</ul>}
    {!entryId && !shares.busy && !shares.error && !entries.length && <div className="library-empty"><UsersIcon /><h2>{t('sharing.empty')}</h2></div>}
    {leavingShare && <RemoveLibraryShareDialog accountId={accountId} entryId={leavingShare.entryId} name={leavingShare.name}
      close={() => setLeavingShare(undefined)} removed={() => void refresh(true)} />}
  </section>
}
