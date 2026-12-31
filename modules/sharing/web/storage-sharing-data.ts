import { watchPage } from '../../../web/src/shared/api/page-events'
import { useEffect } from 'react'
import { Code, ConnectError, createClient } from '@connectrpc/connect'
import { rpcTransport } from '../../../web/src/shared/api/api'
import { AccountStorageService } from '../../../web/src/rpc/cloud/v1/account_storage_pb'

export const storageApi = createClient(AccountStorageService, rpcTransport)
const sharedFileUploaded = 'clara:shared-file-uploaded'

export function refreshSharedFiles(entryId: string) {
  window.dispatchEvent(new CustomEvent(sharedFileUploaded, {detail:entryId}))
}

export function useStorageWatch(entryId: string | undefined, refresh: (quiet: boolean) => void, enabled = true) {
  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    const {signal} = controller
    async function watch() {
      let after = 0n
      while (!signal.aborted) {
        try {
          const events = entryId ? watchPage('entry', {entryId,after},signal) : watchPage('shares',{after},signal)
          for await (const event of events) {
            if (event.sequence === after && !('reset' in event && event.reset)) continue
            after = event.sequence
            void refresh(true)
          }
        } catch (reason) {
          const code = ConnectError.from(reason).code
          if (signal.aborted || code === Code.Unauthenticated) return
          if (code === Code.NotFound || code === Code.PermissionDenied) {
            void refresh(true)
            return
          }
        }
        if (!signal.aborted) await new Promise(resolve => window.setTimeout(resolve,1000))
      }
    }
    const uploaded = (event: Event) => {
      if (!entryId || (event as CustomEvent<string>).detail === entryId) void refresh(true)
    }
    void watch()
    window.addEventListener(sharedFileUploaded, uploaded)
    return () => {
      controller.abort()
      window.removeEventListener(sharedFileUploaded, uploaded)
    }
  },[entryId, refresh, enabled])
}
