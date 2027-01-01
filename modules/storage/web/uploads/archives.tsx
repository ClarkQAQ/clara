import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { rich, t } from '../../../../web/src/shared/i18n'
import { useCallback, useEffect, useRef, useState } from 'react'
import { FileArchive } from 'lucide-react'
import { uploadRequest } from '../../../../web/src/shared/api/upload-request'
import { downloadURL, reportUploadProgress } from '../../../../web/src/shared/api/transfers'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { DisplayError, checkHttpResponse } from '../../../../web/src/shared/errors/errors'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { libraryJSON, mutation, notifyLibraryChanged, type LibraryNode } from '../library-nodes'
import { showTransfers, showTransfersEvent } from './upload-task-store'

type Job = {
  id: string
  name: string
  state: 'uploading' | 'queued' | 'running' | 'waiting' | 'done' | 'failed' | 'cancelled'
  operation: 'export' | 'extract' | 'import' | 'skill'
  conflicts?: number
  reason?: string
  processed?: number
  total?: number
  bytes?: number
  created_at: number
  updated_at: number
}

const errors: Record<string, string> = {
  get zip_size_limit() { return t('library.archive.size') },
  get zip_expanded_limit() { return t('library.archive.unpacked') },
  get zip_entry_limit() { return t('library.archive.count') },
  get zip_target_changed() { return t('library.archive.changed') },
  get permission_denied() { return t('library.archive.denied') },
  get file_size_limit() { return t('library.archive.file') },
  get zip_invalid() { return t('library.archive.invalid') },
  get quota_exceeded() { return t('library.archive.full') },
}
const transfers = new Map<string, AbortController>()
const changed = 'clara:archive-jobs'
function refresh() { window.dispatchEvent(new Event(changed)) }

export async function exportArchive(nodes: LibraryNode[]) {
  const name = (nodes.length === 1 ? nodes[0].name : t('app.library')) + '.zip'
  await libraryJSON('archives', {}, mutation('POST', {operation:'export', name, ids:nodes.map(n => n.id)}))
  showTransfers()
}

async function upload(job: Job, file: File) {
  if (file.size !== (job.bytes || 0) || file.name !== job.name) throw new DisplayError(() => t('library.archive.original'))
  const {id} = job
  const controller = new AbortController()
  const {signal} = controller
  transfers.set(id, controller)
  refresh()
  try {
    while (job.state === 'uploading') {
      const offset = job.processed || 0
      const {url, size, idleTimeoutMs} = await libraryJSON<{url: string; size: number; idleTimeoutMs?: number}>(
        'archives', {id, action: 'part'}, {method: 'POST', signal})
      const data = file.slice(offset, offset + size)
      const query: Record<string, string> = {id, offset: String(offset)}
      const request = {method: 'PUT', body: data, signal, idleTimeoutMs}
      if (url) {
        const progress = reportUploadProgress(data.size, signal, (bytes, timer) =>
          libraryJSON('archives', {id, action: 'progress'}, {...mutation('POST', {offset, bytes}), signal: timer}), idleTimeoutMs)
        const response = checkHttpResponse(await uploadRequest(new URL(url, location.origin), {...request, redirect: 'error'}, undefined, progress))
        const etag = response.headers.get('ETag')
        if (!etag) throw new DisplayError(() => t('library.archive.parts'))
        query.action = 'confirm'
        query.etag = etag
      }
      try {
        job = await libraryJSON<Job>('archives', query, url ? {method: 'PUT', signal} : request)
      } catch (error) {
        signal.throwIfAborted()
        // A lost response can follow a committed part. Never replay it on a guess.
        const current = await libraryJSON<Job>('archives', {id}, {signal}).catch(() => undefined)
        signal.throwIfAborted()
        if (!current || current.id !== id) throw error
        const next = offset + data.size
        const committed = next === file.size
          ? ['queued', 'running', 'waiting', 'done'].includes(current.state)
          : current.state === 'uploading' && current.processed === next
        if (!committed) throw error
        job = current
      }
    }
  } catch (e) {
    if (!signal.aborted) throw e
  } finally {
    transfers.delete(id)
    refresh()
  }
}

export async function extractArchive(id: string) {
  const job = await libraryJSON<Job>('archives', {}, mutation('POST', {operation: 'extract', ids: [id]}))
  window.dispatchEvent(new CustomEvent(changed, {detail: job}))
  showTransfers()
}

async function change(job: Job, action: string) {
  if (action === 'cancel') transfers.get(job.id)?.abort()
  const result = await libraryJSON<{url?: string}>('archives', {id:job.id,action}, {method:'POST'})
  if (result.url) downloadURL(result.url,job.name)
  refresh()
}

function describe(job: Job) {
  const count = job.processed || 0
  switch (job.state) {
    case 'cancelled': return t('library.canceled')
    case 'done': return job.operation === 'export' ? t('library.packed') : t('library.extracted')
    case 'failed': return errors[job.reason || ''] || t('library.failed')
    case 'uploading': return transfers.has(job.id) ? t('library.uploadPercent', { percent: Math.floor(count * 100 / (job.bytes || 1)) }) : t('library.interrupted')
    case 'queued': return t('library.pending')
    case 'waiting': return t('library.conflicts', { count: job.conflicts })
    case 'running': return t('library.progress', { completed: count, total: (job.total ? ' / ' + job.total : '') })
  }
}

export function ArchiveRow({job, review}: {job: Job; review: (job: Job) => void}) {
  const report = useErrorReporter()
  const [busy,setBusy] = useState(false)
  const picker = useRef<HTMLInputElement>(null)
  function run(action:string) {
    setBusy(true)
    void change(job,action).catch(report).finally(() => setBusy(false))
  }
  return <li className="upload-panel-item" data-status={job.state}>
    <span className="upload-panel-icon"><FileArchive /></span>
    <div className="upload-panel-details">
      <span className="upload-panel-name" title={job.name}>{job.name}</span>
      <span className="upload-panel-status">{describe(job)}</span>
    </div>
    {job.state === 'waiting' && <button className="chip" disabled={busy} onClick={() => review(job)}>{t('library.process')}</button>}
    {job.state === 'failed' && <button className="chip" disabled={busy} onClick={() => run('retry')}>{t('common.retry')}</button>}
    {job.state === 'done' && job.operation === 'export' && <button className="chip" disabled={busy} onClick={() => run('download')}>{t('documents.download')}</button>}
    {job.state === 'uploading' && !transfers.has(job.id) && <>
      <input type="file" hidden accept=".zip" ref={picker} onChange={event => {
        const file = event.target.files?.[0]
        if (file) void upload(job,file).catch(report)
        event.target.value = ''
      }} />
      <button className="chip" onClick={() => picker.current?.click()}>{t('library.resume')}</button>
    </>}
    {!finished(job) &&
      <button className="chip" disabled={busy} onClick={() => run('cancel')}>{t('common.cancel')}</button>}
  </li>
}

function ArchiveConflicts({job, close}: {job: Job; close: () => void}) {
  const report = useErrorReporter()
  const [conflicts,setConflicts] = useState<string[]>([])
  const [more,setMore] = useState(false)
  const [busy,setBusy] = useState(true)
  function run(action:string) {
    setBusy(true)
    void change(job,action).then(close).catch(report).finally(() => setBusy(false))
  }
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void libraryJSON<string[]>('archives',{id:job.id, action:'conflicts'},{signal}).then(rows => {
      setMore(rows.length > 50)
      setConflicts(rows.slice(0,50))
    }).catch(e => {
      if (!signal.aborted) {
        close()
        report(e)
      }
    }).finally(() => {if (!signal.aborted) setBusy(false)})
    return () => controller.abort()
  },[job.id, report, close])
  async function list() {
    setBusy(true)
    try {
      const rows = await libraryJSON<string[]>('archives',{id:job.id, action:'conflicts', cursor:conflicts?.at(-1) || ''})
      setMore(rows.length > 50)
      setConflicts([...(conflicts || []),...rows.slice(0,50)])
    } finally { setBusy(false) }
  }
  return <Dialog title={t('library.conflicts', { count: job.conflicts })} close={close} closeDisabled={busy}>
      <div className="work-form">
        <p>{t('library.overwriteWarning')}</p>
        <div className="archive-conflicts">
          {conflicts.map(name => <div key={name}>{name}</div>)}
          {more && <button className="chip" disabled={busy} onClick={() => void list().catch(report)}>{t('knowledge.loadMore')}</button>}
        </div>
        <div className="archive-choices">
          <button className="chip danger" disabled={busy} onClick={() => run('overwrite')}>{t('library.overwrite')}</button>
          <button className="chip" disabled={busy} onClick={() => run('skip')}>{t('library.skip')}</button>
          <button className="primary" disabled={busy} onClick={() => run('rename')}>{t('library.rename')}</button>
        </div>
      </div>
    </Dialog>
}

function finished(job: Job) {
  return job.state === 'done' || job.state === 'failed' || job.state === 'cancelled'
}

export function useArchiveJobs() {
  const [review,setReview] = useState<Job>()
  const closeReview = useCallback(() => setReview(undefined),[])
  const [jobs,setJobs] = useState<Job[]>([])
  const [loadError, setLoadError] = useState(false)
  const [version,setVersion] = useState(0)
  const [cursor,setCursor] = useState('')
  const [pages,setPages] = useState(1)
  const previous = useRef(new Map<string,string>())
  usePageChange('archives', () => setVersion(v => v + 1))
  useEffect(() => {
    function update(event: Event) {
      // A small archive can finish before the first list request.
      if (event instanceof CustomEvent && event.detail) previous.current.set(event.detail.id, event.detail.state)
      setVersion(v => v + 1)
    }
    window.addEventListener(changed, update)
    window.addEventListener(showTransfersEvent, update)
    return () => {
      window.removeEventListener(changed, update)
      window.removeEventListener(showTransfersEvent, update)
    }
  },[])
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    async function load() {
      try {
        let after = ''
        const rows: Job[] = []
        for (let i = 0; i < pages; i++) {
          const result = await libraryJSON<Job[]>('archives',{cursor:after},{signal})
          rows.push(...result.slice(0,50))
          after = result.length > 50 ? rows.at(-1)!.id : ''
          if (!after) break
        }
        if (signal.aborted) return
        if (rows.some(job => job.operation !== 'export' && job.state === 'done' &&
          previous.current.has(job.id) && previous.current.get(job.id) !== 'done')) notifyLibraryChanged()
        previous.current = new Map(rows.map(job => [job.id,job.state]))
        setLoadError(false)
        setCursor(after)
        setJobs(rows)
      } catch {
        if (!signal.aborted) setLoadError(true)
      }
    }
    void load()
    return () => controller.abort()
  }, [version, pages])

  const finishedCount = jobs.filter(finished).length
  async function clear() {
    await libraryJSON('archives', {action: 'clear'}, {method: 'POST'})
    setJobs(current => current.filter(job => !finished(job)))
    setCursor('')
    setPages(1)
    refresh()
  }

  return {
    jobs, finishedCount, canClear: finishedCount > 0 || !!cursor, clear, setReview,
    active: jobs.some(job => job.state === 'running' || job.state === 'queued' || transfers.has(job.id)),
    failed: jobs.some(job => job.state === 'failed' || job.state === 'waiting' || job.state === 'uploading' && !transfers.has(job.id)),
    review: review && <ArchiveConflicts job={review} close={closeReview} />,
    continuation: loadError
      ? <li className="upload-panel-item">{rich('library.historyFailed', { retry: <button className="chip" onClick={refresh}>{t('common.retry')}</button> })}</li>
      : cursor && <li className="upload-panel-item"><button className="chip" onClick={() => setPages(n => n + 1)}>{t('knowledge.loadMore')}</button></li>,
  }
}
