import { webTimeouts } from '../../../shared/api/timeouts'
import { t } from '../../../shared/i18n'
import { useEffect, useRef, useState } from 'react'
import type { ListAutomationMessagesResponse } from '../../../rpc/cloud/v1/integrations_pb'
import { api } from '../../../shared/api/api'
import { useErrorReporter } from '../../../shared/errors/error-provider'

export function useAutomationInbox(automationId: string, before: bigint) {
  const report = useErrorReporter()
  const [snapshot, setSnapshot] = useState<{ before: bigint; value: ListAutomationMessagesResponse }>()
  const [failed, setFailed] = useState(false)
  const [busy, setBusy] = useState(true)
  const refresh = useRef<() => void>(undefined)

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let timer: number | undefined
    let pending = false
    let refreshQueued = false
    let unread = false

    async function load(quiet = false) {
      window.clearTimeout(timer)
      if (signal.aborted) return
      if (pending) {
        if (!quiet) refreshQueued = true
        return
      }
      pending = true
      if (!quiet) {
        setBusy(true)
        setFailed(false)
      }
      try {
        const value = await api.listAutomationMessages({ automationId, before }, { signal, timeoutMs: webTimeouts.http_timeout })
        if (!signal.aborted) {
          unread = value.messages.some(message => !message.readByClara)
          setSnapshot({ before, value })
          setFailed(false)
        }
      } catch (reason) {
        if (!signal.aborted && !quiet) {
          setFailed(true)
          report(reason)
        }
      } finally {
        pending = false
        if (!signal.aborted) {
          if (refreshQueued) {
            refreshQueued = false
            void load()
          } else {
            if (!quiet) setBusy(false)
            if (unread && !document.hidden) timer = window.setTimeout(() => void load(true), 2000)
          }
        }
      }
    }

    function onVisibilityChange() {
      if (document.hidden) window.clearTimeout(timer)
      else if (unread) void load(true)
    }

    refresh.current = () => void load()
    document.addEventListener('visibilitychange', onVisibilityChange)
    void load()
    return () => {
      controller.abort()
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  }, [automationId, before, report])

  return {
    data: snapshot?.before === before ? snapshot.value : undefined,
    error: failed ? t('automations.inbox.retry') : '', busy,
    refresh: () => refresh.current?.(),
  }
}
