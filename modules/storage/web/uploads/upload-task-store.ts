import { t } from '../../../../web/src/shared/i18n'
import type { UploadProgress } from '../../../../web/src/shared/api/upload-request'
import { errorMessage } from '../../../../web/src/shared/errors/errors'

export const showTransfersEvent = 'clara:show-transfers'
export function showTransfers() { window.dispatchEvent(new Event(showTransfersEvent)) }

export type UploadTask = {
  id: string
  name: string
  createdAt: number
  status: 'uploading' | 'processing' | 'succeeded' | 'failed'
  progress?: number
  error?: string
}

export function pendingUpload(task: UploadTask) {
  return task.status === 'uploading' || task.status === 'processing'
}

type UploadAttempt = {id: string; file: File; signal: AbortSignal; onProgress: UploadProgress}

type UploadRequest<T> = {
  file: File
  key?: string
  run: (attempt: UploadAttempt) => Promise<T>
  onSuccess?: (result: T) => void | Promise<void>
  onError?: (reason: unknown) => void | Promise<void>
}

export function createUploadTaskStore(report: (reason: unknown) => void) {
  const listeners = new Set<() => void>()
  const active = new Map<string, {key?: string; controller: AbortController}>()
  const retries = new Map<string, () => void>()
  let tasks: readonly UploadTask[] = []

  function publish(next: readonly UploadTask[]) {
    tasks = next
    for (const listener of listeners) listener()
  }

  function replace(task: UploadTask) {
    publish(tasks.map(previous => previous.id === task.id ? task : previous))
  }

  function busy(key: string) {
    return Array.from(active.values()).some(upload => upload.key === key)
  }

  function notify<T>(effect: ((value: T) => void | Promise<void>) | undefined, value: T) {
    try { void Promise.resolve(effect?.(value)).catch(report) }
    catch (reason) { report(reason) }
  }

  function start<T>({file, key, run, onSuccess, onError}: UploadRequest<T>) {
    if (key && busy(key)) return
    const id = crypto.randomUUID()
    const initial: UploadTask = {id, name: file.name, createdAt: Date.now(), status: 'uploading'}

    function attempt(retry = false) {
      if (active.has(id) || (key && busy(key))) return
      const controller = new AbortController()
      const {signal} = controller
      active.set(id, {key, controller})
      retries.delete(id)
      if (retry) replace(initial)
      else {
        publish([initial, ...tasks])
        showTransfers()
      }

      let current = initial
      function onProgress(progress: Parameters<UploadProgress>[0]) {
        if (active.get(id)?.controller !== controller) return
        const status = progress === 'processing' ? 'processing' : 'uploading'
        const percent = typeof progress === 'number' ? progress : undefined
        if (current.status === status && current.progress === percent) return
        current = {...initial, status, progress:percent}
        replace(current)
      }

      async function finish() {
        let result: T
        try {
          result = await run({id, file, signal, onProgress})
        } catch (reason) {
          if (signal.aborted) return
          active.delete(id)
          retries.set(id, () => attempt(true))
          replace({...initial, status:'failed', get error() { return errorMessage(reason) || t('library.retryError') }})
          notify(onError, reason)
          return
        }
        if (signal.aborted) return
        active.delete(id)
        replace({...initial, status:'succeeded'})
        notify(onSuccess, result)
      }
      void finish()
    }

    attempt()
  }

  return {
    getSnapshot: () => tasks,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    start,
    busy,
    retry: (id: string) => retries.get(id)?.(),
    clearFinished(finished: readonly UploadTask[]) {
      const cleared = new Set(finished)
      publish(tasks.filter(task => {
        if (!cleared.has(task)) return true
        retries.delete(task.id)
        return false
      }))
    },
    reset() {
      for (const {controller} of active.values()) controller.abort()
      active.clear()
      retries.clear()
      publish([])
    },
  }
}
