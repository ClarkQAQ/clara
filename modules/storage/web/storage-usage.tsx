import { usePageRevision } from '../../../web/src/shared/api/page-events'
import { t } from '../../../web/src/shared/i18n'
import { useEffect, useState } from 'react'
import type { GetUsageResponse } from '../../../web/src/rpc/cloud/v1/accounts_pb'
import { api } from '../../../web/src/shared/api/api'
import { formatBytes } from '../../../web/src/shared/lib/format-bytes'

type Report = (reason: unknown) => void

export function useStorageUsage(revision: number, report?: Report) {
  const change = usePageRevision('library')
  const [usage, setUsage] = useState<GetUsageResponse>()
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void api.getUsage({}, {signal}).then(result => {
      if (!signal.aborted) setUsage(result)
    }).catch(reason => {
      if (!signal.aborted) {
        setUsage(undefined)
        report?.(reason)
      }
    })
    return () => controller.abort()
  }, [revision, report, change])
  if (!usage) return
  const {storageBytes, storageQuota, storageDisabled} = usage
  const quota = storageDisabled ? t('library.unavailable') : storageQuota ? formatBytes(storageQuota) : t('library.unlimited')
  return {storageBytes, storageQuota, storageDisabled, used: formatBytes(storageBytes), quota}
}

export function LibraryStorageUsage({revision}: {revision: number}) {
  const usage = useStorageUsage(revision)
  return usage && <span className="library-storage-usage" role="status" aria-label={t('library.storage')}>
    {usage.storageDisabled ? t('library.disabled', { used: usage.used }) : usage.used + ' / ' + usage.quota}
  </span>
}
