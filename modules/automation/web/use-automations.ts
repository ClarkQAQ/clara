import { usePageChange } from '../../../web/src/shared/api/page-events'
import { locale, t } from '../../../web/src/shared/i18n'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { useCallback, useEffect, useRef, useState } from 'react'
import { AutomationSchema, type Automation } from '../../../web/src/rpc/cloud/v1/integrations_pb'
import { api } from '../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { errorMessage } from '../../../web/src/shared/errors/errors'
import type { ConfirmActionOptions } from '../../../web/src/shared/ui/dialog'

export type AutomationInput = MessageInitShape<typeof AutomationSchema>

export type AutomationDraft = Pick<Automation, 'title' | 'expression' | 'prompt'> &
  Partial<Pick<Automation, 'id' | 'enabled'>> & { trigger?: AutomationInput['trigger'] }

export type TriggerKind = NonNullable<Automation['trigger']['case']>
export const triggerLabels = { cron: 'automations.trigger.schedule', inbox: 'automations.inbox.title', imap: 'automations.trigger.imap' } as const

export function useAutomations(enabled: boolean, onDelete: (id: string) => void) {
  const report = useErrorReporter()
  const [items, setItems] = useState<Automation[]>([])
  const [busy, setBusy] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [failure, setFailure] = useState<{ reason: unknown }>()
  const loadError = failure ? errorMessage(failure.reason) : ''
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const pending = useRef(false)
  const runRequests = useRef(new Map<string, string>())
  const revision = useRef(0)
  const refresh = useCallback(async () => {
    const current = ++revision.current
    setFailure(undefined)
    try {
      const result = await api.listAutomations({})
      if (current === revision.current) {
        setItems(result.automations)
        setLoaded(true)
      }
    } catch (error) {
      if (current === revision.current) setFailure({ reason: error })
      throw error
    }
  }, [])
  useEffect(() => {
    if (enabled) void refresh().catch(report)
  }, [enabled, refresh, report])

  usePageChange('automations', () => void refresh().catch(report), enabled)

  function put(item: Automation) {
    revision.current++
    setItems(previous => [...previous.filter(entry => entry.id !== item.id), item]
      .sort((a, b) => a.title.localeCompare(b.title, locale()) || a.id.localeCompare(b.id)))
  }

  async function perform(action: () => Promise<void>) {
    if (pending.current) return
    pending.current = true
    setBusy(true)
    try {
      await action()
    } catch (reason) {
      report(reason)
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  function toggle(item: Automation) {
    return perform(async () => {
      const result = await api.putAutomation({ automation: { ...item, enabled: !item.enabled } })
      if (result.automation) put(result.automation)
      void refresh().catch(report)
    })
  }

  function run(item: Automation) {
    return perform(async () => {
      const requestId = runRequests.current.get(item.id) ?? crypto.randomUUID()
      runRequests.current.set(item.id, requestId)
      await api.runAutomationNow({ automationId: item.id, requestId })
      runRequests.current.delete(item.id)
    })
  }

  function remove(item: Automation) {
    setConfirmation({
      title: t('automations.delete'),
      description: t(item.trigger.case === 'inbox' || item.trigger.case === 'imap'
        ? 'automations.deleteMessages' : 'automations.deleteWarning', { title: item.title }),
      label: t('automations.deleteTask'),
      danger: true,
      run: async () => {
        await api.deleteAutomation({ id: item.id })
        revision.current++
        setItems(previous => previous.filter(entry => entry.id !== item.id))
        runRequests.current.delete(item.id)
        onDelete(item.id)
        await refresh().catch(report)
      },
    })
  }

  return { items, loaded, loadError, refresh, put, remove, toggle, run, busy, confirmation, setConfirmation }
}

export type AutomationStore = ReturnType<typeof useAutomations>
