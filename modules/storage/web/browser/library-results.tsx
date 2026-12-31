import { t } from '../../../../web/src/shared/i18n'
import { exportArchive } from '../uploads/archives'
import type { useLibraryNavigation } from './use-library-navigation'
import { selectable } from './use-library-entries'
import { LibraryGrid } from './library-grid'
import { useRef, useState, type ReactNode } from 'react'
import { Folder, MoreHorizontal, Star } from 'lucide-react'
import { LibraryThumbnail, useThumbnails, type Thumbnails } from './library-thumbnail'
import { formatAccountDateTime, relativeAccountTime } from '../../../../web/src/shared/lib/account-time'
import { Checkbox } from '../../../../web/src/shared/ui/checkbox'
import { type useComposerLibrary } from '@clara/chat/web/composer/attachments/composer-library'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { FileSelectionActions } from './library-file-selection'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { TooltipButton, useControlTooltip } from '../../../../web/src/shared/ui/tooltip'
import { libraryCreatorLabel, libraryNodeTitle, nodeLabels, type LibraryNode } from '../library-nodes'
import { accountInitials } from '@clara/account/web/account-identity'
import { LibraryName } from '../library-name'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'

function NodeSkeletonRows({ count }: { count: number }) {
  return Array.from({ length: count }, (_, index) => (
    <li key={index} className="node-skeleton" aria-hidden="true">
      <span className="node-item">
        <span className="node-thumbnail" />
        <span className="node-skeleton-text"><span /><span /></span>
      </span>
    </li>
  ))
}

function LibraryListItem({ node, images, title, timezone, pressed, disabled, onClick }: {
  node: LibraryNode
  images: Thumbnails
  title: string
  timezone: string
  pressed?: boolean
  disabled: boolean
  onClick: () => void
}) {
  const stamp = useRef<HTMLTimeElement>(null)
  const creator = libraryCreatorLabel(node)
  const exactTime = node.modifiedAt > 0 ? formatAccountDateTime(node.modifiedAt, timezone) : ''
  const tip = useControlTooltip({ tooltip: exactTime })
  const size = node.kind === 'folder' || node.kind === 'page' || node.kind === 'skill'
    ? '' : formatBytes(BigInt(node.size))
  return <>
    <button type="button" className="node-item" aria-pressed={pressed} disabled={disabled}
      aria-describedby={exactTime ? tip.id : undefined}
      onFocus={(event) => {
        if (stamp.current && event.currentTarget.matches(':focus-visible')) tip.show(stamp.current)
      }}
      onBlur={tip.hide}
      onClick={() => { tip.hide(); onClick() }}>
      <LibraryThumbnail className="node-thumbnail" file={node} images={images} />
      <span className="node-item-text">
        <LibraryName name={title} sharing={node.sharing} />
        <small className="node-item-meta">
          <span>{nodeLabels[node.kind] || t('documents.file')}</span>
          {exactTime && <span>· <time ref={stamp} dateTime={new Date(node.modifiedAt).toISOString()}
            onPointerEnter={tip.enter} onPointerLeave={tip.leave} onPointerDown={tip.hide}>
            {relativeAccountTime(node.modifiedAt)}
          </time></span>}
          {size && <span>· {size}</span>}
        </small>
        <small className="node-creator-mobile" title={creator}>{creator}</small>
      </span>
    </button>
    {exactTime && !tip.open && <span id={tip.id} hidden>{exactTime}</span>}
    {tip.popover}
    <span className="node-creator" title={creator}>
      <span className="avatar" aria-hidden="true">{accountInitials(creator)}</span>
      <span>{creator}</span>
    </span>
  </>
}

export function LibraryResults({navigation, menuId, showActions, chat, move}: {
  navigation: ReturnType<typeof useLibraryNavigation>
  menuId?: string
  showActions: (node: LibraryNode, anchor: HTMLButtonElement) => void
  chat: ReturnType<typeof useComposerLibrary>
  move: () => void
}) {
  const { entries, layout, q, favorites, category, owner, source, open } = navigation
  const {
    list, firstError, nextError, more, next, refresh, results, moreButton, sentinel, hasMore, firstGap, restorePage,
    selection, selecting, selectedNodes, focusID, clearSelection, toggleFavorite,
  } = entries
  const images = useThumbnails(layout === 'list')
  const report = useErrorReporter()
  const { timezone } = usePreferences()
  const [downloading, setDownloading] = useState(false)
  const downloadPending = useRef(false)
  async function downloadSelection() {
    if (downloadPending.current) return
    if (!selectedNodes.length) return
    downloadPending.current = true
    setDownloading(true)
    try {
      await exportArchive(selectedNodes)
    } catch (reason) {
      report(reason)
    } finally {
      downloadPending.current = false
      setDownloading(false)
    }
  }
  function renderNode(node: LibraryNode, preview?: ReactNode) {
    const title = libraryNodeTitle(node)
    const canSelect = selectable(node)
    const selected = canSelect && selection.ids.has(node.id)
    const togglesSelection = selecting && canSelect
    const disabled = togglesSelection && (selection.busy || chat.busy)
    const activate = () => togglesSelection ? selection.toggle(node.id) : open(node)
    return <>
      {canSelect && (
        <label className="library-file-checkbox">
          <Checkbox round={!!preview}
            aria-label={t('library.select', { title })}
            ref={node.id === focusID ? selection.focusCheckbox : undefined}
            checked={selected}
            disabled={selection.busy || chat.busy}
            onChange={(e) => selection.toggle(node.id, e.target.checked)}
          />
        </label>
      )}
      {preview
        ? <button type="button" className="node-item" aria-pressed={togglesSelection ? selected : undefined}
          title={title} disabled={disabled} onClick={activate}>
          {preview}
        </button>
        : <LibraryListItem node={node} images={images} title={title} timezone={timezone}
          pressed={togglesSelection ? selected : undefined}
          disabled={disabled} onClick={activate} />}
      <span className="node-row-actions">
        <TooltipButton className="icon" label={t(node.favorite ? 'library.unfavoriteNamed' : 'library.favoriteNamed', { title })}
          aria-pressed={node.favorite} onClick={() => toggleFavorite(node)}>
          <Star fill={node.favorite ? 'currentColor' : 'none'} />
        </TooltipButton>
        <TooltipButton className="icon" label={t('library.actions', { path: title })} aria-haspopup="menu"
          aria-expanded={menuId === node.id}
          onClick={(e) => showActions(node, e.currentTarget)}><MoreHorizontal /></TooltipButton>
      </span>
    </>
  }

  return (
    <div className="node-results" data-layout={layout} ref={results}>
      {firstError ? (
        <p role="alert">
          {firstError}{' '}
          <button className="chip" onClick={refresh}>{t('common.retry')}</button>
        </p>
      ) : !list ? (
        <div role="status" aria-label={t('library.loadingAssets')}>
          <ul className="node-list" data-layout={layout}><NodeSkeletonRows count={6} /></ul>
        </div>
      ) : (
        <>
          {list.entries?.length ? (
            layout === 'grid' ? <LibraryGrid key={entries.key + ':' + entries.revision}
              items={list.entries} viewport={results} pages={list} restorePage={restorePage} selected={selection.ids}
              menuId={menuId} render={renderNode} /> :
            <ul className="node-list" data-layout="list" data-selecting={selecting || undefined}>
              {(firstGap < 0 ? list.entries : list.entries.slice(0, firstGap)).map(node => 'kind' in node && <li key={node.id} data-selected={selection.ids.has(node.id) || undefined}>
                {renderNode(node)}
              </li>)}
              {more && <NodeSkeletonRows count={3} />}
            </ul>
          ) : (
            <div className="node-empty">
              <Folder />
              <p>{q.trim() || (!favorites && category !== 'all') || owner || source ? t('library.noResults') : favorites ? t('library.noFavorites') : t('library.empty')}</p>
            </div>
          )}
          {hasMore && <div className="node-continuation">
            {more ? <span role="status" aria-label={t('library.loadingMore')} /> : <>
              {nextError && <span role="alert">{nextError}</span>}
              <button className="chip" type="button" ref={moreButton} onClick={() => void next()}>{nextError ? t('common.retry') : t('knowledge.loadMore')}</button>
            </>}
            <div ref={sentinel} className="node-list-end" aria-hidden="true" />
          </div>}
        </>
      )}
      {selecting && <FileSelectionActions selection={selection} clear={clearSelection}
        startChat={() => void chat.submit(selectedNodes)} starting={chat.busy} chatOnly={selectedNodes.some(n => n.role !== 'owner' || !!n.scope)}
        download={() => void downloadSelection()} downloading={downloading}
        move={move} />}
    </div>
  )
}
