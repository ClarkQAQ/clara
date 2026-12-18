import { useCallback, useEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { CircleCheck, Download, Eye, LoaderCircle, Users } from 'lucide-react'
import { formatAccountTime } from './account-time'
import { AccountInfo, AccountLink } from './admin-account-ref'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from './admin-components'
import { api, downloadURL, prepareAdminBlob } from './api'
import { Checkbox } from './checkbox'
import { Dialog } from './dialog'
import { useErrorReporter } from './error-provider'
import { DisplayError } from './errors'
import { ReadOnlyFilePreview } from './file-preview'
import { CopyIcon, TrashIcon } from './openai-icons'
import { DataTable, field, Filters, ListContinuation, ListStatus, mergeListRows, PanelStatus, RowActions, usePagedList, usePanel } from './panels'
import { usePreferences } from './preferences'
import { AdminBlobSort, type AdminBlob, type AdminBlobReference, type AdminDeleteBlobsResponse, type AdminListBlobsRequest } from './rpc/cloud/v1/admin_blobs_pb'
import type { AccountReference } from './rpc/cloud/v1/observability_pb'
import { StatusLabel } from './settings-components'
import { formatBytes } from './workspace'
import './admin-blobs.css'

const orders = [
  [AdminBlobSort.TOUCHED_AT, false, '使用时间降序'], [AdminBlobSort.TOUCHED_AT, true, '使用时间升序'],
  [AdminBlobSort.CREATED_AT, false, '创建时间降序'], [AdminBlobSort.CREATED_AT, true, '创建时间升序'],
  [AdminBlobSort.SIZE, false, '文件大小降序'], [AdminBlobSort.SIZE, true, '文件大小升序'],
] as const
const columns = ['文件', 'MIME 类型', '文件大小', '创建时间', '使用时间', '引用账号', '操作']
const kinds: Record<string, string> = {
  '': '文件', instructions: '自定义指令', resident_instructions: '个人 Agent 指令', legacy_instructions: '旧版指令',
  skill_pack: '技能包', sticker_pack: '表情包', index: '记忆文档', knowledge: '知识空间', memory: '重要记忆',
  project_instructions: '项目指令', home_greetings: '首页问候语', conversation_files: '会话文件',
}
type Filter = Pick<AdminListBlobsRequest, 'digestPrefix' | 'referenced' | 'sort' | 'ascending'>

async function downloadBlob(digest: string) {
  const grant = await prepareAdminBlob(digest, false)
  downloadURL(grant.url, grant.name)
}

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

function BlobPreview({blob, close}: {blob: AdminBlob; close: () => void}) {
  const report = useErrorReporter()
  const load = useCallback((signal: AbortSignal) => prepareAdminBlob(blob.digest, true, signal), [blob.digest])
  const name = blob.name || blob.digest
  return <Dialog title={name} titleHint close={close} className="file-preview-dialog admin-blob-preview" headerActions={
    <button type="button" className="chip" onClick={() => void downloadBlob(blob.digest).catch(report)}>下载原文件</button>
  }>
    <div className="file-preview-body">
      <ReadOnlyFilePreview file={{path: blob.digest, name, size: blob.size}} load={load} />
    </div>
  </Dialog>
}

function BlobReferences({blob, close}: {blob: AdminBlob; close: () => void}) {
  const [account, setAccount] = useState<AccountReference>()
  const panel = usePagedList({
    key: blob.digest, first: '',
    load: (cursor, signal) => api.adminListBlobReferences({digest: blob.digest, cursor}, {signal}),
    next: page => page.nextCursor,
    merge: (current, page) => ({...page, references: [...current.references, ...page.references]}),
  })
  const groups = new Map<string, AdminBlobReference[]>()
  for (const row of panel.data?.references ?? []) {
    if (!row.account) continue
    const group = groups.get(row.account.id)
    if (group) group.push(row)
    else groups.set(row.account.id, [row])
  }
  return <Dialog title="引用账号" className="admin-blob-references" close={close}>
    <code>{blob.digest}</code>
    <ListStatus {...panel} />
    {panel.data && !groups.size && <p className="subtle">无引用</p>}
    {[...groups].map(([id, rows]) => <section key={id}>
      <header><AccountLink account={rows[0].account} open={setAccount} /><span className="subtle">{String(rows[0].accountReferences)} 处引用</span></header>
      <small className="subtle">{id}</small>
      {rows.map((row, index) => <div className="admin-blob-path" key={index}>
        <StatusLabel>{kinds[row.kind] ?? row.kind}</StatusLabel>
        {row.trashed && <StatusLabel tone="warning">回收站</StatusLabel>}
        <code>{row.path}</code>
      </div>)}
    </section>)}
    <ListContinuation {...panel} />
    {account && <AccountInfo account={account} close={() => setAccount(undefined)} />}
  </Dialog>
}

function BlobDeletion({digests, close, refresh}: {digests: string[]; close: () => void; refresh: () => void}) {
  const cancel = useRef<HTMLButtonElement>(null)
  const pending = useRef(false)
  const [busy, setBusy] = useState(false)
  const [second, setSecond] = useState(false)
  const [changed, setChanged] = useState(false)
  const [result, setResult] = useState<AdminDeleteBlobsResponse>()
  const [keys, setKeys] = useState(digests)
  const [version, setVersion] = useState(0)
  const report = useErrorReporter()
  const panel = usePanel(signal => api.adminPreviewBlobDeletion({digests: keys}, {signal}), String(version))
  const impact = panel.data
  const more = !second && !!impact?.references
  function reset(next: string[], stale: boolean) {
    setKeys(next)
    setSecond(false)
    setResult(undefined)
    setChanged(stale)
    setVersion(n => n + 1)
    cancel.current?.focus()
  }
  async function submit() {
    if (pending.current || !impact || panel.busy || panel.error) return
    if (more) {
      setSecond(true)
      cancel.current?.focus()
      return
    }
    pending.current = true
    setBusy(true)
    try {
      const outcome = await api.adminDeleteBlobs({digests: keys, revision: impact.revision, confirmReferences: second})
      refresh()
      if (outcome.failedDigests.length || outcome.reusedDigests.length) setResult(outcome)
      else close()
    } catch (reason) {
      const code = ConnectError.from(reason).code
      if (code === Code.Aborted) reset(keys, true)
      else {
        if (code === Code.NotFound) {
          refresh()
          close()
        }
        report(reason)
      }
    } finally {
      pending.current = false
      setBusy(false)
    }
  }
  if (result) return <Dialog title="部分 Blob 未删除" close={close} className="confirmation-dialog" initialFocus={cancel}>
    <div className="dialog-confirmation-content">
      {!!result.failedDigests.length && <div>存储清理失败{result.failedDigests.map(key => <p key={key}><code>{key}</code></p>)}</div>}
      {!!result.reusedDigests.length && <div>已被重新引用{result.reusedDigests.map(key => <p key={key}><code>{key}</code></p>)}</div>}
      <div className="dialog-actions">
        <button ref={cancel} type="button" className="chip" onClick={close}>关闭</button>
        <button type="button" className="chip" onClick={() => reset([...result.failedDigests, ...result.reusedDigests], false)}>重试</button>
      </div>
    </div>
  </Dialog>

  return <Dialog title={second ? '清理引用并永久删除' : '删除 Blob'} close={close} className="confirmation-dialog"
    initialFocus={cancel} closeDisabled={busy}>
    <div className="dialog-confirmation-content">
      <PanelStatus {...panel} />
      {!panel.busy && !panel.error && impact && <>
        {changed && !second && <span role="alert">引用已变化，请重新确认。</span>}
        {second ? <div role="alert" className="admin-blob-impact">
          <strong>将清理 {String(impact.accounts)} 个账号的 {String(impact.references)} 处引用，永久删除对应文件。</strong>
          {!!impact.pages && <span>删除 {String(impact.pages)} 个 Wiki 页面及其附件、评论和修订。</span>}
          {!!impact.skills && <span>删除 {String(impact.skills)} 个技能及其目录。</span>}
          {!!impact.spaceResets && <span>清空 {String(impact.spaceResets)} 个知识空间的首页正文。</span>}
          {!!impact.additionalFiles && <span>额外删除 {String(impact.additionalFiles)} 个关联文件。</span>}
          <span>此操作无法撤销。</span>
        </div> : <>
          <span>永久删除 {String(impact.objects)} 个 Blob，共 {formatBytes(impact.bytes)}？</span>
          {keys.length === 1 && <code className="subtle">{keys[0]}</code>}
        </>}
      </>}
      <div className="dialog-actions">
        <button type="button" className="chip" ref={cancel} disabled={busy} onClick={close}>取消</button>
        <button type="button" className="chip danger admin-blob-confirm" disabled={busy || panel.busy || !!panel.error || !impact}
          aria-busy={busy} onClick={() => void submit()}>
          {busy && <LoaderCircle size={16} aria-hidden="true" />}
          {busy ? second ? '正在清理引用并删除…' : '正在删除…' : more ? '继续' : second ? '清理引用并删除' : '永久删除'}
        </button>
      </div>
    </div>
  </Dialog>
}
