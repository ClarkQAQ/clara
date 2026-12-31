import manifest from '../../../web/app-routes.json' with { type: 'json' }
import { libraryFileID } from './library-id.ts'

export function checkStorageRoute(pattern: string, params: Partial<Record<string, string>>, query?: URLSearchParams) {
  if (pattern === manifest.pages.sharedStorageEntry && !libraryFileID(params.entryId)) return false
  for (const field of ['file', 'folder']) {
    const id = query?.get(field)
    if (id && !libraryFileID(id)) return false
  }
  return true
}
