import { Code, ConnectError } from '@connectrpc/connect'
import { LoaderCircle } from 'lucide-react'
import { useCallback, useRef, useState } from 'react'
import type { AdminBlob, AdminBlobReference, AdminDeleteBlobsResponse } from '../../../rpc/cloud/v1/admin_blobs_pb'
import type { AccountReference } from '../../../rpc/cloud/v1/observability_pb'
import { api } from '../../../shared/api/api'
import { downloadURL, prepareAdminBlob } from '../../../shared/api/transfers'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { Dialog } from '../../../shared/ui/dialog'
import { ListContinuation, ListStatus, usePagedList } from '../../../shared/ui/forms/paged-list'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { StatusLabel } from '../../../shared/ui/forms/settings-components'
import { formatBytes } from '../../../shared/lib/format-bytes'
import { ReadOnlyFilePreview } from '../../documents/file-preview'
import { AccountInfo, AccountLink } from '../admin-account-ref'

const kinds: Record<string, string> = {
  '': '文件', instructions: '自定义指令', resident_instructions: '个人 Agent 指令', legacy_instructions: '旧版指令',
  skill_pack: '技能包', sticker_pack: '表情包', index: '记忆文档', knowledge: '知识空间', memory: '重要记忆',
  project_instructions: '项目指令', home_greetings: '首页问候语', conversation_files: '会话文件',
}

export async function downloadBlob(digest: string) {
  const grant = await prepareAdminBlob(digest, false)
  downloadURL(grant.url, grant.name)
}

export function BlobPreview({blob, close}: {blob: AdminBlob; close: () => void}) {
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

export function BlobReferences({blob, close}: {blob: AdminBlob; close: () => void}) {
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

export function BlobDeletion({digests, close, refresh}: {digests: string[]; close: () => void; refresh: () => void}) {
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
