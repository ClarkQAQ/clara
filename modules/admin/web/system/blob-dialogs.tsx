import { t } from '../../../../web/src/shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { LoaderCircle } from 'lucide-react'
import { useCallback, useRef, useState } from 'react'
import type { AdminBlob, AdminBlobReference, AdminDeleteBlobsResponse } from '../../../../web/src/rpc/cloud/v1/admin_blobs_pb'
import type { AccountReference } from '../../../../web/src/rpc/cloud/v1/observability_pb'
import { api } from '../../../../web/src/shared/api/api'
import { downloadURL, prepareAdminBlob } from '../../../../web/src/shared/api/transfers'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { ListContinuation, ListStatus, usePagedList } from '../../../../web/src/shared/ui/forms/paged-list'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'
import { ReadOnlyFilePreview } from '@clara/documents/web/file-preview'
import { AccountInfo, AccountLink } from '../admin-account-ref'

const kinds: Record<string, string> = {
  get ''() { return t('admin.model.file') },
  get instructions() { return t('admin.blobs.instructions') },
  get resident_instructions() { return t('admin.blobs.agent') },
  get memory() { return t('admin.blobs.memory') },
  get home_greetings() { return t('admin.blobs.greetings') },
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
    <button type="button" className="chip" onClick={() => void downloadBlob(blob.digest).catch(report)}>{t('admin.blobs.download')}</button>
  }>
    <div className="file-preview-body">
      <ReadOnlyFilePreview file={{path: blob.digest, name, size: blob.size}} load={load} />
    </div>
  </Dialog>
}

export function BlobReferences({blob, close}: {blob: AdminBlob; close: () => void}) {
  const [account, setAccount] = useState<AccountReference>()
  const panel = usePagedList({
    changes: 'admin-blobs',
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
  return <Dialog title={t('admin.blobs.references')} className="admin-blob-references" close={close}>
    <code>{blob.digest}</code>
    <ListStatus {...panel} />
    {panel.data && !groups.size && <p className="subtle">{t('admin.blobs.unreferenced')}</p>}
    {[...groups].map(([id, rows]) => <section key={id}>
      <header><AccountLink account={rows[0].account} open={setAccount} /><span className="subtle">{t('admin.blobs.referenceCount', {count: rows[0].accountReferences})}</span></header>
      <small className="subtle">{id}</small>
      {rows.map((row, index) => <div className="admin-blob-path" key={index}>
        <StatusLabel>{kinds[row.kind] ?? row.kind}</StatusLabel>
        {row.trashed && <StatusLabel tone="warning">{t('admin.blobs.trash')}</StatusLabel>}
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
  if (result) return <Dialog title={t('admin.blobs.partial')} close={close} className="confirmation-dialog" initialFocus={cancel}>
    <div className="dialog-confirmation-content">
      {!!result.failedDigests.length && <div>{t('admin.blobs.failed')}{result.failedDigests.map(key => <p key={key}><code>{key}</code></p>)}</div>}
      {!!result.reusedDigests.length && <div>{t('admin.blobs.reused')}{result.reusedDigests.map(key => <p key={key}><code>{key}</code></p>)}</div>}
      <div className="dialog-actions">
        <button ref={cancel} type="button" className="chip" onClick={close}>{t('common.close')}</button>
        <button type="button" className="chip" onClick={() => reset([...result.failedDigests, ...result.reusedDigests], false)}>{t('common.retry')}</button>
      </div>
    </div>
  </Dialog>

  return <Dialog title={second ? t('admin.blobs.cleanPermanently') : t('admin.blobs.delete')} close={close} className="confirmation-dialog"
    initialFocus={cancel} closeDisabled={busy}>
    <div className="dialog-confirmation-content">
      <PanelStatus {...panel} />
      {!panel.busy && !panel.error && impact && <>
        {changed && !second && <span role="alert">{t('admin.blobs.changed')}</span>}
        {second ? <div role="alert" className="admin-blob-impact">
          <strong>{t('admin.blobs.impact', {accounts: t('admin.blobs.accounts', {count: impact.accounts}), references: t('admin.blobs.referenceCount', {count: impact.references})})}</strong>
          {!!impact.pages && <span>{t('admin.blobs.removePages', {count: impact.pages})}</span>}
          {!!impact.skills && <span>{t('admin.blobs.removeSkills', {count: impact.skills})}</span>}
          {!!impact.additionalFiles && <span>{t('admin.blobs.removeAdditional', {count: impact.additionalFiles})}</span>}
          <span>{t('admin.blobs.irreversible')}</span>
        </div> : <>
          <span>{t('admin.blobs.confirmDelete', {count: impact.objects, size: formatBytes(impact.bytes)})}</span>
          {keys.length === 1 && <code className="subtle">{keys[0]}</code>}
        </>}
      </>}
      <div className="dialog-actions">
        <button type="button" className="chip" ref={cancel} disabled={busy} onClick={close}>{t('common.cancel')}</button>
        <button type="button" className="chip danger admin-blob-confirm" disabled={busy || panel.busy || !!panel.error || !impact}
          aria-busy={busy} onClick={() => void submit()}>
          {busy && <LoaderCircle size={16} aria-hidden="true" />}
          {busy ? second ? t('admin.blobs.cleaning') : t('admin.blobs.deleting') : more ? t('admin.continue') : second ? t('admin.blobs.clean') : t('admin.blobs.permanentDelete')}
        </button>
      </div>
    </div>
  </Dialog>
}
