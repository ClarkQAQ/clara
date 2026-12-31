import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { webTimeouts } from '../../../../web/src/shared/api/timeouts'
import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import type { ListAutomationMessagesResponse } from '../../../../web/src/rpc/cloud/v1/integrations_pb'
import { api } from '../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'

export function useAutomationInbox(automationId: string, before: bigint) {
  const report = useErrorReporter()
  const [snapshot, setSnapshot] = useState<{ before: bigint; value: ListAutomationMessagesResponse }>()
  const [failed, setFailed] = useState(false)
  const [busy, setBusy] = useState(true)
  const refresh = useRef<(quiet?: boolean) => void>(undefined)

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let pending = false
    let refreshQueued = false

    async function load(quiet = false) {
      if (signal.aborted) return
      if (pending) {
        refreshQueued = true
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
          }
        }
      }
    }

    refresh.current = load
    void load()
    return () => controller.abort()
  }, [automationId, before, report])

  usePageChange('automation-inbox', () => refresh.current?.(true))

  return {
    data: snapshot?.before === before ? snapshot.value : undefined,
    error: failed ? t('automations.inbox.retry') : '', busy,
    refresh: () => refresh.current?.(),
  }
}
