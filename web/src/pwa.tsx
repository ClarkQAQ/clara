import { createContext, useCallback, useContext, useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ConfirmAction } from './dialog'
import { Switch } from './form-controls'
import { SettingRow, SettingsGroup } from './settings-components'
import { clearPwaCaches, hasPwaShell, withPwaRegistration } from './pwa-cache'
import { activeBuildVersion, prepareOfflineCache, pwaAutoUpdateKey, pwaUpdateIdleMs, pwaUpdateIntervalMs, updateDisposition, watchUpdateWorker,
  type PwaUpdateGuard, type PwaWorkerState } from './pwa-update'
import { advancePwaResetEpoch, isClaraRegistration, isClaraWorker, pwaResetEpochKey, pwaScope, pwaScript, readPwaResetEpoch, unregisterPwaRegistration,
  type PwaUnregisterStatus } from './pwa-unregister'
import './pwa.css'

type InstallPrompt = Event & {prompt: () => Promise<{outcome: 'accepted' | 'dismissed'}>}
type CheckStatus = 'idle' | 'checking' | 'finished' | 'failed'
type ApplyStatus = 'idle' | 'applying' | 'busy' | 'failed'
type UpdateRequest = {worker: ServiceWorker; automatic: boolean; confirmed: boolean; timeout: number}
type ControllerBuild = {worker: ServiceWorker; version: string}
type ControllerProbe = {worker: ServiceWorker; result: Promise<boolean>}

type PwaContextValue = {
  build?: string; supported: boolean; serverAvailable: boolean; paused: boolean
  automatic: boolean; setAutomatic: (value: boolean) => void
  checkStatus: CheckStatus; applyStatus: ApplyStatus; downloading: boolean; downloadFailed: boolean; available: boolean
  check: () => void; apply: () => void
  installed: boolean; installable: boolean; install: () => void
  registerGuard: (guard: PwaUpdateGuard) => () => void
  canUnregister: boolean; unregisterStatus: PwaUnregisterStatus; unregister: () => Promise<void>
}

const PwaContext = createContext<PwaContextValue | null>(null)
const emptyWorker: PwaWorkerState = {waiting: null, downloading: false, downloadFailed: false}
const activationTimeoutMs = 12_000
let confirmedUnload = false

export function pwaUpdateConfirmedUnload() {
  return confirmedUnload
}

function usePwa() {
  const context = useContext(PwaContext)
  if (!context) throw new Error('PwaProvider is missing')
  return context
}

export function usePwaUnregister() {
  const {canUnregister, unregisterStatus, unregister} = usePwa()
  return {canUnregister, unregisterStatus, unregister}
}

export function usePwaUpdateGuard({dirty, busy, autoBlocked, autoAllowed}: PwaUpdateGuard) {
  const {registerGuard} = usePwa()
  useLayoutEffect(() => registerGuard({dirty, busy, autoBlocked, autoAllowed}), [registerGuard, dirty, busy, autoBlocked, autoAllowed])
}

function readAutomaticUpdate() {
  try {
    return localStorage.getItem(pwaAutoUpdateKey) !== 'false'
  } catch {
    return true
  }
}

function hasEditFocus() {
  if (document.querySelector('dialog[open]')) return true
  const active = document.activeElement
  if (active?.closest('.composer')) return false
  return !!active?.matches('input:not([type=button], [type=checkbox], [type=radio], [readonly], [disabled]), textarea:not([readonly], [disabled]), [contenteditable=true]')
}

export function PwaProvider({serverAvailable, children, enabled = true}: {serverAvailable: boolean; children: ReactNode; enabled?: boolean}) {
  const build = document.querySelector<HTMLMetaElement>('meta[name="clara-build"]')?.content
  const workers = enabled && import.meta.env.PROD && build && 'serviceWorker' in navigator ? navigator.serviceWorker : undefined
  const [automatic, setAutomatic] = useState(readAutomaticUpdate)
  const [registration, setRegistration] = useState<ServiceWorkerRegistration>()
  const [workerState, setWorkerState] = useState(emptyWorker)
  const [activeVersion, setActiveVersion] = useState<string>()
  const [checkStatus, setCheckStatus] = useState<CheckStatus>('idle')
  const [applyStatus, setApplyStatus] = useState<ApplyStatus>('idle')
  const [confirm, setConfirm] = useState(false)
  const [prompt, setPrompt] = useState<InstallPrompt>()
  const [installed, setInstalled] = useState(false)
  const [openedEpoch] = useState(readPwaResetEpoch)
  const [paused, setPaused] = useState(false)
  const [unregisterStatus, setUnregisterStatus] = useState<PwaUnregisterStatus>('idle')
  const unregistering = useRef<Promise<void> | null>(null)
  const fenced = useRef(false)
  const guards = useRef(new Set<PwaUpdateGuard>())
  const settings = useRef({automatic, serverAvailable})
  const lastActivity = useRef(Date.now())
  const registered = useRef<ServiceWorkerRegistration | null>(null)
  const checking = useRef<Promise<boolean> | null>(null)
  const watch = useRef<ReturnType<typeof watchUpdateWorker> | null>(null)
  const request = useRef<UpdateRequest | null>(null)
  const reloading = useRef(false)
  const controllerBuild = useRef<ControllerBuild | null>(null)
  const controllerProbe = useRef<ControllerProbe | null>(null)
  const available = !paused && (!!workerState.waiting || !!activeVersion && activeVersion !== build)

  useLayoutEffect(() => {
    settings.current = {automatic, serverAvailable}
  }, [automatic, serverAvailable])

  const registerGuard = useCallback((guard: PwaUpdateGuard) => {
    guards.current.add(guard)
    return () => { guards.current.delete(guard) }
  }, [])

  const currentEpoch = useCallback(() => !fenced.current && readPwaResetEpoch() === openedEpoch, [openedEpoch])

  const rememberRegistration = useCallback((value: ServiceWorkerRegistration | undefined) => {
    if (!currentEpoch()) return
    registered.current = value ?? null
    setRegistration(value)
    if (!value) setWorkerState(emptyWorker)
  }, [currentEpoch])

  const clearRequest = useCallback(() => {
    if (!request.current) return
    window.clearTimeout(request.current.timeout)
    request.current = null
  }, [])

  const pause = useCallback(() => {
    if (fenced.current) return
    fenced.current = true
    setPaused(true)
    clearRequest()
    registered.current = null
    controllerBuild.current = null
    setRegistration(undefined)
    setActiveVersion(undefined)
    setWorkerState(emptyWorker)
    setCheckStatus('idle')
    setApplyStatus('idle')
    setConfirm(false)
    setPrompt(undefined)
  }, [clearRequest])

  const unregister = useCallback(() => {
    if (unregistering.current) return unregistering.current
    if (!workers || unregisterStatus === 'done') return Promise.resolve()
    const cacheOnly = unregisterStatus === 'cache-failed'
    if (!cacheOnly) advancePwaResetEpoch()
    pause()
    setUnregisterStatus('running')
    const pending = withPwaRegistration(() => unregisterPwaRegistration(() => workers.getRegistration(pwaScope), location.origin, clearPwaCaches, cacheOnly))
      .then(setUnregisterStatus, () => setUnregisterStatus(cacheOnly ? 'cache-failed' : 'failed')).finally(() => { unregistering.current = null })
    unregistering.current = pending
    return pending
  }, [pause, unregisterStatus, workers])

  const canAutoUpdate = useCallback(() => {
    return settings.current.automatic && navigator.onLine && document.visibilityState === 'visible' &&
      Date.now() - lastActivity.current >= pwaUpdateIdleMs && !hasEditFocus()
  }, [])

  const reload = useCallback((confirmed: boolean) => {
    if (reloading.current || !currentEpoch()) return
    reloading.current = true
    confirmedUnload = confirmed
    setApplyStatus('applying')
    window.setTimeout(() => {
      reloading.current = false
      confirmedUnload = false
      setApplyStatus('idle')
    }, activationTimeoutMs)
    window.location.reload()
  }, [currentEpoch])

  function apply(automatic: boolean, confirmed = false) {
    if (request.current || reloading.current || !workers || !currentEpoch()) return
    if (automatic && (!settings.current.serverAvailable || !canAutoUpdate())) return
    const disposition = updateDisposition(guards.current, automatic, confirmed)
    if (disposition !== 'ready') {
      if (!automatic && disposition === 'busy') setApplyStatus('busy')
      if (disposition === 'confirm') setConfirm(true)
      return
    }
    const worker = registered.current?.waiting
    if (worker?.state !== 'installed' || !isClaraWorker(worker, location.origin)) {
      const active = controllerBuild.current
      if (active && active.worker === workers.controller && active.version !== build) reload(confirmed)
      return
    }
    const timeout = window.setTimeout(() => {
      clearRequest()
      watch.current?.refresh()
      setApplyStatus('failed')
    }, activationTimeoutMs)
    request.current = {worker, timeout, automatic, confirmed}
    setApplyStatus('applying')
    try {
      worker.postMessage({type: 'SKIP_WAITING'})
    } catch {
      clearRequest()
      setApplyStatus('failed')
    }
  }

  const refreshController = useCallback(async () => {
    if (!currentEpoch()) return false
    watch.current?.refresh()
    const controller = workers?.controller
    if (!controller || !isClaraWorker(controller, location.origin)) {
      controllerBuild.current = null
      setActiveVersion(undefined)
      return true
    }
    if (controllerBuild.current?.worker === controller) return true
    if (controllerProbe.current?.worker === controller) return controllerProbe.current.result

    const result = activeBuildVersion(controller).then(version => {
      if (!currentEpoch() || workers?.controller !== controller) return false
      if (version) controllerBuild.current = {worker: controller, version}
      setActiveVersion(version)

      const pending = request.current
      if (!pending || pending.worker !== controller) return !!version
      clearRequest()
      if (!version || version === build) {
        setApplyStatus(version ? 'idle' : 'failed')
        return !!version
      }
      const disposition = updateDisposition(guards.current, pending.automatic, pending.confirmed)
      if (disposition === 'ready' && (!pending.automatic || settings.current.serverAvailable && canAutoUpdate())) {
        reload(pending.confirmed)
      } else {
        setApplyStatus(pending.automatic || disposition === 'confirm' ? 'idle' : 'busy')
      }
      return true
    }).finally(() => {
      if (controllerProbe.current?.result === result) controllerProbe.current = null
    })
    controllerProbe.current = {worker: controller, result}
    return result
  }, [build, canAutoUpdate, clearRequest, currentEpoch, reload, workers])

  const check = useCallback(async (manual: boolean) => {
    if (!workers || !settings.current.serverAvailable || !currentEpoch()) return
    if (manual) {
      setCheckStatus('checking')
      setApplyStatus(current => current === 'applying' ? current : 'idle')
    }
    try {
      checking.current ??= withPwaRegistration(async () => {
        if (!currentEpoch() || !settings.current.serverAvailable) return false
        const existing = await workers.getRegistration(pwaScope)
        if (!currentEpoch() || !settings.current.serverAvailable) return false
        const latest = existing?.installing ?? existing?.waiting ?? existing?.active
        const value = existing && isClaraWorker(latest, location.origin) ? existing :
          await workers.register(pwaScript, {scope: pwaScope, updateViaCache: 'none'})
        if (!currentEpoch()) return false
        rememberRegistration(value)
        const [known, prepared] = await Promise.all([refreshController(), (async () => {
          const active = value.active
          let prepared = true
          if (openedEpoch && build && active?.state === 'activated' && isClaraWorker(active, location.origin) && !await hasPwaShell(build) && currentEpoch()) {
            const version = controllerBuild.current?.worker === active ? controllerBuild.current.version : await activeBuildVersion(active)
            if (version === build && currentEpoch()) prepared = await prepareOfflineCache(active, build)
          }
          if (currentEpoch() && settings.current.serverAvailable) await value.update()
          return prepared
        })()])
        if (!currentEpoch()) return false
        watch.current?.refresh()
        return known && prepared
      }).finally(() => { checking.current = null })
      const known = await checking.current
      if (!currentEpoch()) return
      if (manual) setCheckStatus(known ? 'finished' : 'failed')
      else if (known) setApplyStatus(current => current === 'failed' ? 'idle' : current)
    } catch {
      if (manual && currentEpoch()) setCheckStatus('failed')
    }
  }, [build, currentEpoch, openedEpoch, refreshController, rememberRegistration, workers])

  useEffect(() => {
    if (!workers) return
    const update = () => { void refreshController() }
    const replyWithVersion = (event: MessageEvent) => {
      if (event.data?.type === 'GET_CLIENT_VERSION') event.ports[0]?.postMessage(build)
    }
    const refreshVisible = () => {
      if (document.visibilityState === 'visible') update()
    }
    workers.addEventListener('controllerchange', update)
    workers.addEventListener('message', replyWithVersion)
    document.addEventListener('visibilitychange', refreshVisible)
    update()
    void workers.getRegistration(pwaScope).then(value => { if (value) rememberRegistration(value) }).catch(() => {})
    return () => {
      workers.removeEventListener('controllerchange', update)
      workers.removeEventListener('message', replyWithVersion)
      document.removeEventListener('visibilitychange', refreshVisible)
      clearRequest()
    }
  }, [build, clearRequest, refreshController, rememberRegistration, workers])

  useEffect(() => {
    if (!registration) return
    const observer = watchUpdateWorker(registration, state => { if (currentEpoch()) setWorkerState(state) },
      worker => isClaraWorker(worker, location.origin))
    watch.current = observer
    return () => {
      observer.stop()
      watch.current = null
    }
  }, [currentEpoch, registration])

  useEffect(() => {
    if (!workers || !serverAvailable || paused) return
    const update = () => {
      if (document.visibilityState === 'visible') void check(false)
    }
    update()
    const timer = window.setInterval(update, pwaUpdateIntervalMs)
    document.addEventListener('visibilitychange', update)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', update)
    }
  }, [check, paused, serverAvailable, workers])

  useEffect(() => {
    if (!workers) return
    const touched = () => { lastActivity.current = Date.now() }
    const sync = (event: StorageEvent) => {
      if ((event.key === null || event.key === pwaResetEpochKey) && !currentEpoch()) pause()
      if (event.key !== null && event.key !== pwaAutoUpdateKey) return
      const enabled = readAutomaticUpdate()
      settings.current.automatic = enabled
      setAutomatic(enabled)
    }
    window.addEventListener('storage', sync)
    window.addEventListener('pointerdown', touched, true)
    window.addEventListener('keydown', touched, true)
    window.addEventListener('input', touched, true)
    window.addEventListener('scroll', touched, true)
    document.addEventListener('visibilitychange', touched)
    if (!currentEpoch()) pause()
    return () => {
      window.removeEventListener('storage', sync)
      window.removeEventListener('pointerdown', touched, true)
      window.removeEventListener('keydown', touched, true)
      window.removeEventListener('input', touched, true)
      window.removeEventListener('scroll', touched, true)
      document.removeEventListener('visibilitychange', touched)
    }
  }, [currentEpoch, pause, workers])

  const tryAutomatic = useEffectEvent(() => apply(true))
  useEffect(() => {
    if (!available || !automatic || !serverAvailable || applyStatus === 'applying' || applyStatus === 'failed' || confirm) return
    let timer: number
    function schedule() {
      const delay = Math.max(1000, pwaUpdateIdleMs - (Date.now() - lastActivity.current))
      timer = window.setTimeout(() => {
        tryAutomatic()
        schedule()
      }, delay)
    }
    schedule()
    return () => window.clearTimeout(timer)
  }, [applyStatus, automatic, available, confirm, serverAvailable])

  useEffect(() => {
    const mode = window.matchMedia('(display-mode: standalone)')
    const sync = () => setInstalled(mode.matches || (navigator as Navigator & {standalone?: boolean}).standalone === true)
    const offer = (event: Event) => {
      if (!currentEpoch()) return
      event.preventDefault()
      setPrompt(event as InstallPrompt)
    }
    const installed = () => {
      setInstalled(true)
      setPrompt(undefined)
    }
    sync()
    mode.addEventListener('change', sync)
    window.addEventListener('beforeinstallprompt', offer)
    window.addEventListener('appinstalled', installed)
    return () => {
      mode.removeEventListener('change', sync)
      window.removeEventListener('beforeinstallprompt', offer)
      window.removeEventListener('appinstalled', installed)
    }
  }, [currentEpoch])

  function changeAutomatic(value: boolean) {
    settings.current.automatic = value
    setAutomatic(value)
    try { localStorage.setItem(pwaAutoUpdateKey, String(value)) } catch { /* Keep the in-memory preference. */ }
  }

  return <PwaContext value={{build, supported: !!workers, serverAvailable, paused, automatic, setAutomatic: changeAutomatic,
    checkStatus, applyStatus, downloading: workerState.downloading, downloadFailed: workerState.downloadFailed, available,
    check: () => { void check(true) }, apply: () => apply(false), installed, installable: !paused && !!prompt,
    install: () => {
      if (!prompt || !currentEpoch()) return
      setPrompt(undefined)
      void prompt.prompt().catch(() => {})
    }, registerGuard, canUnregister: !!workers && (isClaraRegistration(registration, location.origin) || unregisterStatus !== 'idle'),
    unregisterStatus, unregister}}>
    {children}
    {confirm && <ConfirmAction action={{title: '立即更新', description: '更新会重新加载页面，未保存的内容可能丢失。', label: '更新',
      run: async () => { apply(false, true) }}} close={() => setConfirm(false)} />}
  </PwaContext>
}

function applyMessage(pwa: PwaContextValue) {
  if (pwa.applyStatus === 'applying') return '正在更新…'
  if (pwa.applyStatus === 'busy') return '请等待当前操作完成后重试'
  if (pwa.applyStatus === 'failed') return '更新失败，请重试'
  return '有新版本可用'
}

export function PwaNotice() {
  const pwa = usePwa()
  const visible = pwa.available || pwa.applyStatus !== 'idle'
  return <div className={visible ? 'pwa-notice' : 'pwa-notice-idle'}>
    <span role="status">{visible ? applyMessage(pwa) : undefined}</span>
    {visible && <button type="button" className="chip" disabled={!pwa.available && !pwa.serverAvailable || pwa.applyStatus === 'applying'}
      onClick={pwa.available ? pwa.apply : pwa.check}>{pwa.available ? '立即更新' : '检查更新'}</button>}
  </div>
}

export function PwaSettings() {
  const pwa = usePwa()
  const status = pwa.paused ? '联网后重新打开 Clara' : !pwa.supported ? '当前环境不支持应用更新' : pwa.available || pwa.applyStatus !== 'idle' ? applyMessage(pwa) :
    !pwa.serverAvailable ? '连接服务器后可检查更新' : pwa.downloading ? '正在下载更新…' :
    pwa.checkStatus === 'checking' ? '正在检查…' : pwa.checkStatus === 'failed' || pwa.downloadFailed ? '检查更新失败' :
    pwa.checkStatus === 'finished' ? '已是最新版本' : undefined
  return <SettingsGroup>
    <SettingRow label="自动更新">
      <Switch label="自动更新" visuallyHiddenLabel checked={pwa.automatic} disabled={!pwa.supported}
        onChange={event => pwa.setAutomatic(event.target.checked)} />
    </SettingRow>
    <SettingRow label="版本更新" description={pwa.build ? <code>{pwa.build.slice(0, 12)}</code> : undefined}>
      <span className={status ? 'subtle' : 'pwa-notice-idle'} role="status">{status}</span>
      {pwa.supported && !pwa.paused && <button type="button" className="chip" disabled={!pwa.available && !pwa.serverAvailable || pwa.checkStatus === 'checking' ||
        pwa.downloading && !pwa.available || pwa.applyStatus === 'applying'}
        onClick={pwa.available ? pwa.apply : pwa.check}>{pwa.available ? '立即更新' : '检查更新'}</button>}
    </SettingRow>
    {(pwa.installable || pwa.installed) && <SettingRow label="安装应用">
      {pwa.installed ? <span className="subtle">已安装</span> : <button type="button" className="chip" onClick={pwa.install}>安装</button>}
    </SettingRow>}
  </SettingsGroup>
}
