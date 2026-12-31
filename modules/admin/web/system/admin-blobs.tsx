import { t } from '../../../../web/src/shared/i18n'
import { CircleCheck, Download, Eye, Users } from 'lucide-react'
import { useEffect, useState } from 'react'
import { AdminBlobSort, type AdminBlob, type AdminListBlobsRequest } from '../../../../web/src/rpc/cloud/v1/admin_blobs_pb'
import { api } from '../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { Checkbox } from '../../../../web/src/shared/ui/checkbox'
import { DataTable, RowActions } from '../../../../web/src/shared/ui/forms/table'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { Filters } from '../../../../web/src/shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../../web/src/shared/ui/forms/paged-list'
import { CopyIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from '../admin-components'
import { BlobDeletion, BlobPreview, BlobReferences, downloadBlob } from './blob-dialogs'
import './admin-blobs.css'

const orders = () => [
  [AdminBlobSort.TOUCHED_AT, false, t('admin.blobs.lastUsed')], [AdminBlobSort.TOUCHED_AT, true, t('admin.blobs.firstUsed')],
  [AdminBlobSort.CREATED_AT, false, t('admin.blobs.newest')], [AdminBlobSort.CREATED_AT, true, t('admin.blobs.oldest')],
  [AdminBlobSort.SIZE, false, t('admin.blobs.largest')], [AdminBlobSort.SIZE, true, t('admin.blobs.smallest')],
] as const
const columns = ['column.file', 'column.mime', 'column.size', 'column.created', 'column.accessed', 'column.references', 'column.actions'] as const
type Filter = Pick<AdminListBlobsRequest, 'digestPrefix' | 'referenced' | 'sort' | 'ascending'>

export function AdminBlobs({heading}: {heading: AdminHeading}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [filter, setFilter] = useState<Filter>({digestPrefix: '', sort: AdminBlobSort.TOUCHED_AT, ascending: false})
  const [version, setVersion] = useState(0)
  const [selected, setSelected] = useState(new Set<string>())
  const [preview, setPreview] = useState<AdminBlob>()
  const [references, setReferences] = useState<AdminBlob>()
  const [deleting, setDeleting] = useState<string[]>()
  const [copied, setCopied] = useState(false)
  const panel = usePagedList({
    changes: 'admin-blobs',
    key: String(version), first: '',
    load: (cursor, signal) => api.adminListBlobs({...filter, cursor}, {signal}),
    next: page => page.nextCursor,
    merge: (current, page, mode) => ({...page, blobs: mergeListRows(current.blobs, page.blobs, mode, row => row.digest)}),
  })
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 2400)
    return () => window.clearTimeout(timer)
  }, [copied])

  function refresh() {
    setSelected(new Set())
    void panel.refresh()
  }
  async function copy(digest: string) {
    try {
      await navigator.clipboard.writeText(digest)
      setCopied(true)
    } catch {
      report(new DisplayError(() => t('admin.blobs.copyFailed')))
    }
  }
  return <>
    {heading(<>
      {selected.size > 0 && <button className="chip danger" type="button" onClick={() => setDeleting([...selected])}>
        <TrashIcon aria-hidden="true" />{t('admin.blobs.deleteSelected', {count: selected.size})}
      </button>}
      <AdminRefreshButton refresh={refresh} />
    </>)}
    <Filters variant="workspace" apply={data => {
      const [sort, ascending] = orders()[Number(field(data, 'order'))]
      const state = field(data, 'references')
      setFilter({digestPrefix: field(data, 'prefix'), referenced: state ? state === 'used' : undefined, sort, ascending})
      setVersion(value => value + 1)
      setSelected(new Set())
    }}>
      <label>{t('admin.blobs.search')}<input name="prefix" type="search" placeholder={t('admin.blobs.prefix')} /></label>
      <label>{t('admin.blobs.referenceStatus')}<select name="references"><option value="">{t('common.all')}</option><option value="used">{t('admin.blobs.referenced')}</option><option value="unused">{t('admin.blobs.unreferenced')}</option></select></label>
      <label>{t('admin.blobs.sort')}<select name="order">{orders().map(([, , label], i) => <option key={i} value={i}>{label}</option>)}</select></label>
    </Filters>
    <ListStatus {...panel} columns={columns.length} />
    {panel.data && <DataTable label={t('admin.blobs.list')} variant="workspace" columns={columns} rows={panel.data.blobs.map(row => {
      const {digest} = row
      const name = row.name || digest
      return {id: digest, cells: [
        <div className="admin-blob-file">
          <Checkbox aria-label={t('admin.blobs.select', {name})} checked={selected.has(digest)} onChange={event => {
            const next = new Set(selected)
            if (event.target.checked) next.add(digest)
            else next.delete(digest)
            setSelected(next)
          }} />
          <AdminEntityButton label={name} detail={digest} onClick={() => setPreview(row)} />
        </div>,
        <AdminText>{row.mimeType || t('admin.unknown')}</AdminText>,
        formatBytes(row.size),
        row.createdAt ? formatAccountTime(row.createdAt, timezone) : t('admin.unknown'),
        formatAccountTime(row.touchedAt, timezone),
        row.accounts ? <button type="button" className="entity-reference" onClick={() => setReferences(row)}>
          {t('admin.blobs.accounts', {count: row.accounts})}
        </button> : <span className="subtle">{t('admin.blobs.unreferenced')}</span>,
        <RowActions label={t('admin.actions', {name})} items={[
          {id: 'preview', label: t('admin.blobs.preview'), icon: <Eye />, action: () => setPreview(row)},
          {id: 'references', label: t('admin.blobs.viewReferences'), icon: <Users />, action: () => setReferences(row)},
          {id: 'download', label: t('admin.blobs.download'), icon: <Download />, action: () => void downloadBlob(digest).catch(report)},
          {id: 'copy', label: t('admin.blobs.copyDigest'), icon: <CopyIcon />, action: () => void copy(digest)},
          {id: 'delete', label: t('common.delete'), danger: true, separated: true, icon: <TrashIcon />, action: () => setDeleting([digest])},
        ]} />,
      ]}
    })} />}
    <ListContinuation {...panel} columns={columns.length} />
    {preview && <BlobPreview blob={preview} close={() => setPreview(undefined)} />}
    {references && <BlobReferences blob={references} close={() => setReferences(undefined)} />}
    {deleting && <BlobDeletion digests={deleting} close={() => setDeleting(undefined)} refresh={refresh} />}
    <div className="app-toast billing-toast" role="status">{copied && <span><CircleCheck />{t('admin.blobs.copied')}</span>}</div>
  </>
}
