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
  offline: {title: '网络已断开', icon: WifiOff},
  unreachable: {title: '服务器暂不可达', icon: CloudOff},
  update: {title: '有新版本可用', icon: RefreshCw},
  failed: {title: '更新失败', icon: CircleX},
}
const feedback = {
  connected: '已恢复连接',
  current: '已是最新版本',
  busy: '请等待当前操作完成后重试',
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
  const resetMessage = unregisterStatus === 'done' ? '已注销，联网后重新打开 Clara' :
    unregisterStatus === 'failed' ? '注销失败' : unregisterStatus === 'cache-failed' ? '部分离线缓存清理失败' : undefined
  const retryReset = unregisterStatus === 'failed' || unregisterStatus === 'cache-failed'
  const disconnected = displayed === 'offline' || displayed === 'unreachable'
  const Icon = displayed && notices[displayed].icon
  const ToastIcon = toast === 'busy' ? Info : CircleCheck

  return <>
    {confirmReset && <ConfirmAction action={{title: '注销 Service Worker',
      description: '注销会删除 Clara 的离线缓存。重新打开 Clara 需要联网。', label: '注销', danger: true, run: unregister}}
      close={() => setConfirmReset(false)} />}
    {!blocked && displayed && Icon && <Dialog className={'confirmation-dialog app-notice' + (notice ? '' : ' closing')}
      title={notices[displayed].title} titleIcon={<Icon aria-hidden="true" />} initialFocus={cancel} close={close}
      description={displayed === 'update' ? '更新会重新加载页面。' : undefined}>
      {disconnected && resetMessage && <p className="subtle" role="status">{resetMessage}</p>}
      <div className="dialog-actions">
        {disconnected && canUnregister && unregisterStatus !== 'done' &&
          <button type="button" className="plain reset-worker" disabled={unregisterStatus === 'running'}
            onClick={() => retryReset ? void unregister() : setConfirmReset(true)}>
            {unregisterStatus === 'running' ? '正在注销…' : unregisterStatus === 'cache-failed' ? '重试清理' :
              retryReset ? '重试注销' : '注销 Service Worker'}
          </button>}
        <button ref={cancel} type="button" className={displayed === 'offline' ? 'primary' : 'chip'} onClick={close}>
          {displayed === 'update' ? '稍后' : displayed === 'offline' ? '知道了' : '取消'}
        </button>
        {displayed === 'unreachable' && <button type="button" className="primary" onClick={retry} disabled={checking}>
          {checking ? '正在连接…' : '重试连接'}
        </button>}
        {!disconnected && <button type="button" className="primary" onClick={update} disabled={!notice || pending}>
          {pending ? '正在更新…' : displayed === 'failed' ? '重试' : '立即更新'}
        </button>}
      </div>
    </Dialog>}
    <div className="app-toast" role="status" aria-atomic="true">
      {showToast && <span key={showToast}><ToastIcon aria-hidden="true" />{feedback[showToast]}</span>}
    </div>
  </>
}
