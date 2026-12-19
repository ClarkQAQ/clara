import type { useLibraryNavigation } from './use-library-navigation'
import { selectable, type useLibraryEntries } from './use-library-entries'
import { useEffect, useRef, useState } from 'react'
import { Folder, MoreHorizontal, Star } from 'lucide-react'
import { NodeIcon } from './library-node-icon'
import { downloadResource, prepareDownload } from '../../../shared/api/transfers'
import { formatAccountDateTime, relativeAccountTime } from '../../../shared/lib/account-time'
import { Checkbox } from '../../../shared/ui/checkbox'
import { DisplayError } from '../../../shared/errors/errors'
import { isChatReference, type useComposerLibrary } from '../../chat/composer/attachments/composer-library'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { isPackKind } from '../library-api'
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

function LibraryThumbnail({ node }: { node: LibraryNode }) {
  const preview = useRef<HTMLSpanElement>(null)
  const [image, setImage] = useState('')
  useEffect(() => {
    const target = preview.current
    if (!target || typeof IntersectionObserver === 'undefined' || node.kind !== 'image' || node.size > 1024 * 1024 || !node.size) return
    const request = new AbortController()
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry?.isIntersecting) return
      observer.disconnect()
      void prepareDownload({ kind: 'library', entryId: node.id }, 'preview', request.signal)
        .then((grant) => {
          if (!request.signal.aborted && grant.contentType.startsWith('image/')) setImage(grant.url)
        }).catch(() => {})
    })
    observer.observe(target)
    return () => {
      observer.disconnect()
      request.abort()
    }
  }, [node.id, node.kind, node.size, node.modifiedAt])
  return <span className="node-thumbnail" ref={preview}>
    {image ? <img src={image} alt="" loading="lazy" onError={() => setImage('')} /> : <NodeIcon kind={node.kind} />}
  </span>
}

function LibraryItemButton({ node, title, timezone, ownerLabel, pressed, disabled, onClick }: {
  node: LibraryNode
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
  const size = node.kind === 'folder' || node.kind === 'space' || node.kind === 'skill' || isPackKind(node.kind)
    ? '' : formatBytes(BigInt(node.size))
  return <>
    <button type="button" className="node-item" aria-pressed={pressed} disabled={disabled}
      aria-describedby={exactTime ? tip.id : undefined}
      onFocus={(event) => {
        if (stamp.current && event.currentTarget.matches(':focus-visible')) tip.show(stamp.current)
      }}
      onBlur={tip.hide}
      onClick={() => { tip.hide(); onClick() }}>
      <LibraryThumbnail node={node} />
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

export function LibraryResults({navigation, entries, accountId, menuId, showActions, chat, move}: {
  navigation: ReturnType<typeof useLibraryNavigation>
  entries: ReturnType<typeof useLibraryEntries>
  accountId?: string
  menuId?: string
  showActions: (node: LibraryNode, anchor: HTMLButtonElement) => void
  chat: ReturnType<typeof useComposerLibrary>
  move: () => void
}) {
  const { layout, q, favorites, category, owner, source, open } = navigation
  const {
    list, firstError, nextError, more, next, refresh, results, moreButton, sentinel,
    selection, selecting, selectedNodes, focusID, clearSelection, toggleFavorite,
  } = entries
  const report = useErrorReporter()
  const { timezone } = usePreferences()
  const [downloading, setDownloading] = useState(false)
  const downloadPending = useRef(false)
  async function downloadSelection() {
    if (downloadPending.current) return
    const nodes = selectedNodes
    if (!nodes.length || nodes.some(node => node.kind === 'folder')) return
    downloadPending.current = true
    setDownloading(true)
    const failed: string[] = []
    try {
      for (const node of nodes) {
        try {
          await downloadResource({kind: 'library', entryId: node.id, name: node.name})
        } catch {
          failed.push(node.name)
        }
      }
      if (failed.length) report(new DisplayError('无法下载：' + failed.join('、')))
    } finally {
      downloadPending.current = false
      setDownloading(false)
    }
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
            <ul className="node-list" data-layout={layout} data-selecting={selecting || undefined}>
              {list.entries.map((node) => {
                const mine = node.ownerId === accountId || node.role === 'owner'
                const sharedFile = !mine && !node.scope
                const ownerLabel = mine ? '你' : node.ownerName || (sharedFile ? unknownLibraryOwner : '')
                const title = libraryNodeTitle(node)
                const canSelect = selectable(node)
                const selected = canSelect && selection.ids.has(node.id)
                const togglesSelection = selecting && canSelect
                return <li key={node.id} data-selected={selected || undefined}>
                  {canSelect && (
                    <label className="library-file-checkbox">
                      <Checkbox
                        aria-label={'选择 ' + title}
                        ref={node.id === focusID ? selection.focusCheckbox : undefined}
                        checked={selected}
                        disabled={selection.busy || chat.busy}
                        onChange={(e) => selection.toggle(node.id, e.target.checked)}
                      />
                    </label>
                  )}
                  <LibraryItemButton node={node} title={title} timezone={timezone}
                    ownerLabel={sharedFile ? ownerLabel : ''} pressed={togglesSelection ? selected : undefined}
                    disabled={togglesSelection && (selection.busy || chat.busy)}
                    onClick={() => togglesSelection ? selection.toggle(node.id) : open(node)} />
                  {ownerLabel && <span className="node-owner" title={ownerLabel}>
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
                </li>
              })}
              {more && <NodeSkeletonRows count={3} />}
            </ul>
          ) : (
            <div className="node-empty">
              <Folder />
              <p>{q.trim() || (!favorites && category !== 'all') || owner || source ? '没有匹配的条目' : favorites ? '暂无收藏' : '暂无条目'}</p>
            </div>
          )}
          {list.nextCursor && <div className="node-continuation">
            {more ? <span role="status" aria-label="正在加载更多资料" /> : <>
              {nextError && <span role="alert">{nextError}</span>}
              <button className="chip" type="button" ref={moreButton} onClick={() => void next()}>{nextError ? '重试' : '加载更多'}</button>
            </>}
            <div ref={sentinel} className="node-list-end" aria-hidden="true" />
          </div>}
        </>
      )}
      {selecting && <FileSelectionActions selection={selection} clear={clearSelection}
        startChat={() => void chat.submit(selectedNodes)} starting={chat.busy} chatOnly={selectedNodes.some(isChatReference)}
        download={() => void downloadSelection()} downloading={downloading}
        move={move} />}
    </div>
  )
}
