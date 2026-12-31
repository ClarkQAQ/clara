import { knowledgePath } from './knowledge-route'

export function openPage({entryId}: {entryId: string}) {
  return knowledgePath({pageId: entryId})
}
