import { createContext, useContext, useLayoutEffect, useState, useSyncExternalStore, type ReactNode } from 'react'
import { useErrorReporter } from './error-provider'
import { usePwaUpdateGuard } from './pwa'
import { UploadPanel } from './upload-panel'
import { createUploadTaskStore } from './upload-task-store'

export type { UploadTask } from './upload-task-store'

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

export function WorkspaceUploads() {
  const store = useUploadTasks()
  const tasks = useSyncExternalStore(store.subscribe, store.getSnapshot)
  usePwaUpdateGuard({busy:tasks.some(task => task.status === 'uploading' || task.status === 'processing')})
  return <UploadPanel tasks={tasks} retry={store.retry} dismiss={store.dismiss} />
}
