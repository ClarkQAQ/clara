import { useEffect, useEffectEvent } from 'react'
import type { BillingOrder } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { api } from '../../../../web/src/shared/api/api'
import { usePageRevision } from '../../../../web/src/shared/api/page-events'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'

export function useOrderChange(id: string | undefined, admin: boolean, busy: boolean, update: (order: BillingOrder) => void) {
  const revision = usePageRevision(admin ? ['billing', 'admin-billing'] : 'billing', !!id)
  const receive = useEffectEvent(update)
  const report = useErrorReporter()
  useEffect(() => {
    if (!id || busy) return
    const request = new AbortController()
    const {signal} = request
    void api.listBillingOrders({id, admin}, {signal}).then(({orders}) => {
      if (!signal.aborted && orders[0]?.id === id) receive(orders[0])
    }, reason => {
      if (!signal.aborted) report(reason)
    })
    return () => request.abort()
  }, [id, admin, busy, revision, report])
}
