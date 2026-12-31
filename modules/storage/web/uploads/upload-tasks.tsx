import { createContext, useContext, useLayoutEffect, useState, useSyncExternalStore, type ReactNode } from 'react'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { usePwaUpdateGuard } from '../../../../web/src/app/pwa/pwa-context'
import { UploadPanel } from './upload-panel'
import { createUploadTaskStore, pendingUpload } from './upload-task-store'

const UploadTasksContext = createContext<ReturnType<typeof createUploadTaskStore> | null>(null)

export function UploadTasksProvider({children}: {children: ReactNode}) {
  const report = useErrorReporter()
  const [store] = useState(() => createUploadTaskStore(report))
  useLayoutEffect(() => store.reset, [store])
  return <UploadTasksContext value={store}>{children}</UploadTasksContext>
}

function useUploadTasks() {
  const store = useContext(UploadTasksContext)
  if (!store) throw new Error('UploadTasksProvider is missing')
  return store
}

export function useStartUpload() {
  return useUploadTasks().start
}

export function useUploadBusy(key: string) {
  const store = useUploadTasks()
  return useSyncExternalStore(store.subscribe, () => store.busy(key))
}

export function WorkspaceUploads({accountId}: {accountId: string}) {
  const store = useUploadTasks()
  const tasks = useSyncExternalStore(store.subscribe, store.getSnapshot)
  usePwaUpdateGuard({busy: tasks.some(pendingUpload)})
  return <UploadPanel accountId={accountId} tasks={tasks} retry={store.retry} clearFinished={store.clearFinished} />
}
