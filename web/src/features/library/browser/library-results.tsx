import { exportArchive } from '../uploads/archives'
import type { useLibraryNavigation } from './use-library-navigation'
import { selectable } from './use-library-entries'
import { LibraryGrid } from './library-grid'
import { useRef, useState, type ReactNode } from 'react'
import { Folder, MoreHorizontal, Star } from 'lucide-react'
import { LibraryThumbnail, useThumbnails, type Thumbnails } from './library-thumbnail'
import { formatAccountDateTime, relativeAccountTime } from '../../../shared/lib/account-time'
import { Checkbox } from '../../../shared/ui/checkbox'
import { type useComposerLibrary } from '../../chat/composer/attachments/composer-library'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { FileSelectionActions } from './library-file-selection'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { TooltipButton, useControlTooltip } from '../../../shared/ui/tooltip'
import { libraryNodeTitle, nodeLabels, unknownLibraryOwner, type LibraryNode } from '../library-nodes'
import { formatBytes } from '../../../shared/lib/format-bytes'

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

function LibraryItemButton({ node, images, title, timezone, ownerLabel, pressed, disabled, onClick }: {
  node: LibraryNode
  images: Thumbnails
  title: string
  timezone: string
  ownerLabel: string
  pressed?: boolean
  disabled: boolean
  onClick: () => void
}) {
  const stamp = useRef<HTMLTimeElement>(null)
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
        <span className="node-name">{title}</span>
        <small className="node-item-meta">
          <span>{nodeLabels[node.kind] || '文件'}</span>
          {exactTime && <span>· <time ref={stamp} dateTime={new Date(node.modifiedAt).toISOString()}
            onPointerEnter={tip.enter} onPointerLeave={tip.leave} onPointerDown={tip.hide}>
            {relativeAccountTime(node.modifiedAt)}
          </time></span>}
          {size && <span>· {size}</span>}
        </small>
        {ownerLabel && <small className="node-owner-mobile" title={ownerLabel}>{ownerLabel}</small>}
      </span>
    </button>
    {exactTime && !tip.open && <span id={tip.id} hidden>{exactTime}</span>}
    {tip.popover}
  </>
}

export function LibraryResults({navigation, accountId, menuId, showActions, chat, move}: {
  navigation: ReturnType<typeof useLibraryNavigation>
  accountId?: string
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
    const mine = node.ownerId === accountId || node.role === 'owner'
    const sharedFile = !mine && !node.scope
    const ownerLabel = mine ? '你' : node.ownerName || (sharedFile ? unknownLibraryOwner : '')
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
            aria-label={'选择 ' + title}
            ref={node.id === focusID ? selection.focusCheckbox : undefined}
            checked={selected}
            disabled={selection.busy || chat.busy}
            onChange={(e) => selection.toggle(node.id, e.target.checked)}
          />
        </label>
      )}
      {preview
        ? <button type="button" className="node-item" aria-pressed={togglesSelection ? selected : undefined}
          title={sharedFile ? title + ' · ' + ownerLabel : title} disabled={disabled} onClick={activate}>{preview}</button>
        : <LibraryItemButton node={node} images={images} title={title} timezone={timezone}
          ownerLabel={sharedFile ? ownerLabel : ''} pressed={togglesSelection ? selected : undefined}
          disabled={disabled} onClick={activate} />}
      {!preview && ownerLabel && <span className="node-owner" title={ownerLabel}>
        <span className="avatar" aria-hidden="true">{Array.from(ownerLabel)[0]}</span>
        <span>{ownerLabel}</span>
      </span>}
      <span className="node-row-actions">
        <TooltipButton className="icon" label={(node.favorite ? '取消收藏 ' : '收藏 ') + title}
          aria-pressed={node.favorite} onClick={() => toggleFavorite(node)}>
          <Star fill={node.favorite ? 'currentColor' : 'none'} />
        </TooltipButton>
        <TooltipButton className="icon" label={title + ' 的操作'} aria-haspopup="menu"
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
          <button className="chip" onClick={refresh}>
            重试
          </button>
        </p>
      ) : !list ? (
        <div role="status" aria-label="正在加载资料">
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
              <p>{q.trim() || (!favorites && category !== 'all') || owner || source ? '没有匹配的条目' : favorites ? '暂无收藏' : '暂无条目'}</p>
            </div>
          )}
          {hasMore && <div className="node-continuation">
            {more ? <span role="status" aria-label="正在加载更多资料" /> : <>
              {nextError && <span role="alert">{nextError}</span>}
              <button className="chip" type="button" ref={moreButton} onClick={() => void next()}>{nextError ? '重试' : '加载更多'}</button>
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
