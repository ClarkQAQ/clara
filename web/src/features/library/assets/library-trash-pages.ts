type Source = 'files' | 'knowledge'
type Entry = {deletedAt: bigint}
type PageStream<T> = {items: T[]; hasMore: boolean}

export function mergeTrashPages<T extends Entry>(files?: PageStream<T>, knowledge?: PageStream<T>): {items: T[]; next?: Source} {
  const items: T[] = []
  let fileIndex = 0
  let knowledgeIndex = 0

  for (;;) {
    const file = files?.items[fileIndex]
    const page = knowledge?.items[knowledgeIndex]
    // Stop where an unseen entry might precede the other stream's head.
    if (!file && files?.hasMore) return {items, next: 'files'}
    if (!page && knowledge?.hasMore) return {items, next: 'knowledge'}
    if (file && (!page || file.deletedAt >= page.deletedAt)) {
      items.push(file)
      fileIndex++
    } else if (page) {
      items.push(page)
      knowledgeIndex++
    } else {
      return {items}
    }
  }
}
