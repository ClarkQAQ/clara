import { useEffect, useState } from 'react'
import type { GetUsageResponse } from '../../rpc/cloud/v1/accounts_pb'
import { api } from '../../shared/api/api'
import { formatBytes } from '../../shared/lib/format-bytes'

type Report = (reason: unknown) => void

export function useStorageUsage(revision: number, report?: Report) {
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
  }, [revision, report])
  if (!usage) return
  const {storageBytes, storageQuota, storageDisabled} = usage
  const quota = storageDisabled ? '不可用' : storageQuota ? formatBytes(storageQuota) : '不限'
  return {storageBytes, storageQuota, storageDisabled, used: formatBytes(storageBytes), quota}
}

export function LibraryStorageUsage({revision}: {revision: number}) {
  const usage = useStorageUsage(revision)
  return usage && <span className="library-storage-usage" role="status" aria-label="存储用量">
    {usage.storageDisabled ? '已用 ' + usage.used + ' · 存储已关闭' : usage.used + ' / ' + usage.quota}
  </span>
}
