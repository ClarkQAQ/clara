import { mergeListRows } from '../../../../web/src/shared/ui/forms/paged-list'

type LogRow = {sequence: bigint}
type History = {running: LogRow[]; entries: LogRow[]; nextBefore: bigint}

export async function loadRequestHistory<T extends History>(before: bigint, current: T | undefined, load: (cursor: bigint) => Promise<T>) {
  const page = await load(before)
  if (!current || !page.nextBefore) return page

  // A long-running request can finish below the first page of results.
  let through = current.entries[0]?.sequence ?? 0n
  const running = new Set(page.running.map(row => row.sequence))
  for (const {sequence} of current.running) {
    if (sequence < through && sequence >= current.nextBefore && !running.has(sequence)) through = sequence
  }
  let cursor = page.nextBefore
  const entries = [...page.entries]
  while (cursor > through) {
    const older = await load(cursor)
    if (older.nextBefore >= cursor) break
    entries.push(...older.entries)
    cursor = older.nextBefore
  }
  return {...page, entries, nextBefore: cursor}
}

export function mergeRequestHistory<T extends History>(current: T, page: T, mode: 'append' | 'refresh'): T {
  if (mode === 'append') {
    const entries = mergeListRows(current.entries, page.entries, mode, row => row.sequence)
    return {...current, entries, nextBefore: page.nextBefore}
  }
  const tail = current.entries.filter(row => row.sequence < page.nextBefore)
  return {...page, entries: [...page.entries, ...tail], nextBefore: current.nextBefore}
}
