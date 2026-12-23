import { t } from '../../shared/i18n'
import { CircleCheck, CircleX, CloudOff, Info, RefreshCw, WifiOff } from 'lucide-react'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ConfirmAction, Dialog } from '../../shared/ui/dialog'
import { useActiveDialog } from '../../shared/errors/error-provider'
import { usePwa } from '../pwa/pwa-context'
import { useServerStatus, type Reachability } from '../../shared/api/server-status'
import './app-notices.css'

type Connection = 'offline' | 'unreachable' | 'dismissed' | null
type Notice = 'offline' | 'unreachable' | 'update' | 'failed'
type Feedback = 'connected' | 'current' | 'busy'

const notices = {
  offline: {get title() { return t('app.offline') }, icon: WifiOff},
  unreachable: {get title() { return t('app.unreachable') }, icon: CloudOff},
  update: {get title() { return t('app.update.available') }, icon: RefreshCw},
  failed: {get title() { return t('app.update.error') }, icon: CircleX},
}
const feedback = {
  get connected() { return t('app.reconnected') },
  get current() { return t('app.update.current') },
  get busy() { return t('app.update.busy') },
}

export function connectionNotice(previous: Connection, status: Reachability): Connection {
  if (status === 'reachable') return null
  if (status === 'checking' || previous === 'dismissed') return previous
  return status
}

type UpdateState = Pick<ReturnType<typeof usePwa>, 'applyStatus' | 'checkStatus' | 'updateWorker' | 'downloading' | 'downloadFailed'>

export function updateFeedback(state: UpdateState): Feedback | null {
  if (state.applyStatus === 'busy') return 'busy'
  if (state.checkStatus === 'finished' && !state.updateWorker && !state.downloading && !state.downloadFailed) return 'current'
  return null
}

function updateFailed(state: UpdateState) {
  if (state.applyStatus === 'failed') return true
  if (state.updateWorker || state.downloading || state.checkStatus === 'checking') return false
  return state.checkStatus === 'failed' || state.downloadFailed
}

export function nextNotice(connection: Connection, state: UpdateState, dismissed: ServiceWorker | null, failureDismissed: boolean): Notice | null {
  if (connection === 'dismissed') return null
  if (connection) return connection
  if (updateFailed(state)) return failureDismissed ? null : 'failed'
  if (state.applyStatus === 'idle' && state.updateWorker && state.updateWorker !== dismissed) return 'update'
  return null
}

function useDisplayedNotice(notice: Notice | null) {
  const [displayed, setDisplayed] = useState(notice)
  useLayoutEffect(() => {
    const reduced = document.documentElement.dataset.reducedMotion
    if (notice || !displayed || reduced === 'true' || !reduced && matchMedia('(prefers-reduced-motion: reduce)').matches) {
      setDisplayed(notice)
      return
    }
    const timer = window.setTimeout(() => setDisplayed(null), 120)
    return () => window.clearTimeout(timer)
  }, [notice, displayed])
  return displayed
}

export function AppNotices() {
  const {status, checking, retry} = useServerStatus()
  const pwa = usePwa()
  const {applyStatus, checkStatus, updateWorker, canUnregister, unregister, unregisterStatus, clearFeedback} = pwa
  const active = useActiveDialog()
  const [previousConnection, setConnection] = useState<Connection>(null)
  const connection = connectionNotice(previousConnection, status)
  const [dismissed, setDismissed] = useState<ServiceWorker | null>(null)
  const [failureDismissed, setFailureDismissed] = useState(false)
  const [confirmReset, setConfirmReset] = useState(false)
  const [toast, setToast] = useState<Feedback | null>(null)
  const cancel = useRef<HTMLButtonElement>(null)

  useLayoutEffect(() => {
    if (previousConnection === connection) return
    if (!connection) setToast('connected')
    setConnection(connection)
  }, [connection, previousConnection])

  const message = updateFeedback(pwa)
  const failed = updateFailed(pwa)
  useLayoutEffect(() => {
    if (!failed) setFailureDismissed(false)
    if (message === 'busy') setDismissed(updateWorker)
    if (message) setToast(message)
    if (message || checkStatus === 'finished') clearFeedback()
  }, [failed, checkStatus, updateWorker, message, clearFeedback])

  const blocked = pwa.confirming || confirmReset || !!active && !active.classList.contains('app-notice')
  const notice = blocked || !connection && !pwa.serverAvailable ? null : nextNotice(connection, pwa, dismissed, failureDismissed)
  const displayed = useDisplayedNotice(notice)
  const showToast = !blocked && !displayed && !connection && toast
  useEffect(() => {
    if (!showToast) return
    const timer = window.setTimeout(() => setToast(null), 3000)
    return () => window.clearTimeout(timer)
  }, [showToast])

  function close() {
    if (notice === 'offline' || notice === 'unreachable') setConnection('dismissed')
    if (notice === 'update' || notice === 'failed') {
      setDismissed(updateWorker)
      if (notice === 'failed') setFailureDismissed(true)
    }
  }

  function update() {
    setDismissed(updateWorker)
    setFailureDismissed(false)
    if (updateWorker) pwa.apply()
    else pwa.check()
  }

  const pending = applyStatus === 'applying' || checkStatus === 'checking'
  const resetMessage = unregisterStatus === 'done' ? t('app.worker.removed') :
    unregisterStatus === 'failed' ? t('app.worker.failed') : unregisterStatus === 'cache-failed' ? t('app.worker.cacheFailed') : undefined
  const retryReset = unregisterStatus === 'failed' || unregisterStatus === 'cache-failed'
  const disconnected = displayed === 'offline' || displayed === 'unreachable'
  const Icon = displayed && notices[displayed].icon
  const ToastIcon = toast === 'busy' ? Info : CircleCheck

  return <>
    {confirmReset && <ConfirmAction action={{title: t('app.worker.title'),
      description: t('app.worker.warning'), label: t('app.worker.action'), danger: true, run: unregister}}
      close={() => setConfirmReset(false)} />}
    {!blocked && displayed && Icon && <Dialog className={'confirmation-dialog app-notice' + (notice ? '' : ' closing')}
      title={notices[displayed].title} titleIcon={<Icon aria-hidden="true" />} initialFocus={cancel} close={close}
      description={displayed === 'update' ? t('app.update.restart') : undefined}>
      {disconnected && resetMessage && <p className="subtle" role="status">{resetMessage}</p>}
      <div className="dialog-actions">
        {disconnected && canUnregister && unregisterStatus !== 'done' &&
          <button type="button" className="plain reset-worker" disabled={unregisterStatus === 'running'}
            onClick={() => retryReset ? void unregister() : setConfirmReset(true)}>
            {unregisterStatus === 'running' ? t('app.worker.removing') : unregisterStatus === 'cache-failed' ? t('app.worker.retryCache') :
              retryReset ? t('app.worker.retry') : t('app.worker.title')}
          </button>}
        <button ref={cancel} type="button" className={displayed === 'offline' ? 'primary' : 'chip'} onClick={close}>
          {displayed === 'update' ? t('app.later') : displayed === 'offline' ? t('app.dismiss') : t('common.cancel')}
        </button>
        {displayed === 'unreachable' && <button type="button" className="primary" onClick={retry} disabled={checking}>
          {checking ? t('app.connecting') : t('app.reconnect')}
        </button>}
        {!disconnected && <button type="button" className="primary" onClick={update} disabled={!notice || pending}>
          {pending ? t('app.update.installing') : displayed === 'failed' ? t('common.retry') : t('app.update.now')}
        </button>}
      </div>
    </Dialog>}
    <div className="app-toast" role="status" aria-atomic="true">
      {showToast && <span key={showToast}><ToastIcon aria-hidden="true" />{feedback[showToast]}</span>}
    </div>
  </>
}
