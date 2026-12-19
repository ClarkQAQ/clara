import { CircleCheck, Download, Eye, Users } from 'lucide-react'
import { useEffect, useState } from 'react'
import { AdminBlobSort, type AdminBlob, type AdminListBlobsRequest } from '../../../rpc/cloud/v1/admin_blobs_pb'
import { api } from '../../../shared/api/api'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { DisplayError } from '../../../shared/errors/errors'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { Checkbox } from '../../../shared/ui/checkbox'
import { DataTable, RowActions } from '../../../shared/ui/forms/table'
import { field } from '../../../shared/ui/forms/form-data'
import { Filters } from '../../../shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../shared/ui/forms/paged-list'
import { CopyIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { formatBytes } from '../../../shared/lib/format-bytes'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from '../admin-components'
import { BlobDeletion, BlobPreview, BlobReferences, downloadBlob } from './blob-dialogs'
import './admin-blobs.css'

const orders = [
  [AdminBlobSort.TOUCHED_AT, false, '使用时间降序'], [AdminBlobSort.TOUCHED_AT, true, '使用时间升序'],
  [AdminBlobSort.CREATED_AT, false, '创建时间降序'], [AdminBlobSort.CREATED_AT, true, '创建时间升序'],
  [AdminBlobSort.SIZE, false, '文件大小降序'], [AdminBlobSort.SIZE, true, '文件大小升序'],
] as const
const columns = ['文件', 'MIME 类型', '文件大小', '创建时间', '使用时间', '引用账号', '操作']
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
  const [toast, setToast] = useState('')
  const panel = usePagedList({
    key: String(version), first: '',
    load: (cursor, signal) => api.adminListBlobs({...filter, cursor}, {signal}),
    next: page => page.nextCursor,
    merge: (current, page, mode) => ({...page, blobs: mergeListRows(current.blobs, page.blobs, mode, row => row.digest)}),
  })
  useEffect(() => {
    if (!toast) return
    const timer = window.setTimeout(() => setToast(''), 2400)
    return () => window.clearTimeout(timer)
  }, [toast])

  function refresh() {
    setSelected(new Set())
    void panel.refresh()
  }
  async function copy(digest: string) {
    try {
      await navigator.clipboard.writeText(digest)
      setToast('已复制摘要')
    } catch {
      report(new DisplayError('无法写入剪贴板'))
    }
  }
  return <>
    {heading(<>
      {selected.size > 0 && <button className="chip danger" type="button" onClick={() => setDeleting([...selected])}>
        <TrashIcon aria-hidden="true" />删除所选（{selected.size}）
      </button>}
      <AdminRefreshButton refresh={refresh} />
    </>)}
    <Filters variant="workspace" apply={data => {
      const [sort, ascending] = orders[Number(field(data, 'order'))]
      const state = field(data, 'references')
      setFilter({digestPrefix: field(data, 'prefix'), referenced: state ? state === 'used' : undefined, sort, ascending})
      setVersion(value => value + 1)
      setSelected(new Set())
    }}>
      <label>搜索文件<input name="prefix" type="search" placeholder="摘要前缀" /></label>
      <label>引用状态<select name="references"><option value="">全部</option><option value="used">有引用</option><option value="unused">无引用</option></select></label>
      <label>排序方式<select name="order">{orders.map(([, , label], i) => <option key={label} value={i}>{label}</option>)}</select></label>
    </Filters>
    <ListStatus {...panel} columns={columns.length} />
    {panel.data && <DataTable label="文件列表" variant="workspace" columns={columns} rows={panel.data.blobs.map(row => {
      const {digest} = row
      const name = row.name || digest
      return {id: digest, cells: [
        <div className="admin-blob-file">
          <Checkbox aria-label={'选择 ' + name} checked={selected.has(digest)} onChange={event => {
            const next = new Set(selected)
            if (event.target.checked) next.add(digest)
            else next.delete(digest)
            setSelected(next)
          }} />
          <AdminEntityButton label={name} detail={digest} onClick={() => setPreview(row)} />
        </div>,
        <AdminText>{row.mimeType || '未知'}</AdminText>,
        formatBytes(row.size),
        row.createdAt ? formatAccountTime(row.createdAt, timezone) : '未知',
        formatAccountTime(row.touchedAt, timezone),
        row.accounts ? <button type="button" className="entity-reference" onClick={() => setReferences(row)}>
          {String(row.accounts)} 个账号
        </button> : <span className="subtle">无引用</span>,
        <RowActions label={name + '的操作'} items={[
          {id: 'preview', label: '预览', icon: <Eye />, action: () => setPreview(row)},
          {id: 'references', label: '查看引用', icon: <Users />, action: () => setReferences(row)},
          {id: 'download', label: '下载原文件', icon: <Download />, action: () => void downloadBlob(digest).catch(report)},
          {id: 'copy', label: '复制摘要', icon: <CopyIcon />, action: () => void copy(digest)},
          {id: 'delete', label: '删除', danger: true, separated: true, icon: <TrashIcon />, action: () => setDeleting([digest])},
        ]} />,
      ]}
    })} />}
    <ListContinuation {...panel} columns={columns.length} />
    {preview && <BlobPreview blob={preview} close={() => setPreview(undefined)} />}
    {references && <BlobReferences blob={references} close={() => setReferences(undefined)} />}
    {deleting && <BlobDeletion digests={deleting} close={() => setDeleting(undefined)} refresh={refresh} />}
    <div className="app-toast billing-toast" role="status">{toast && <span><CircleCheck />{toast}</span>}</div>
  </>
}
