import { sharedStoragePath } from '@clara/sharing/web/share-route'

export function openStorage({entryId, status}: {entryId: string; status: string}) {
  if (entryId && status !== 'owner') return sharedStoragePath(entryId)
}
