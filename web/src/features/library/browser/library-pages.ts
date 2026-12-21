import { createContext } from 'react'
import type { LibraryNode } from '../library-nodes'

export type NodeList = { entries: LibraryNode[]; nextCursor: string }
export type GridPosition = { id: string; index: number; offset: number }
export type UnloadedEntry = { id: string; page: number }

const cachedPages = 12

// Keep stable slots and page boundaries when releasing the metadata of distant rows.
export class LibraryPages {
  readonly entries: (LibraryNode | UnloadedEntry)[] = []
  readonly indices = new Map<string, number>()
  readonly pages: { offset: number; cursor: string }[] = []
  readonly position: GridPosition = { id: '', index: 0, offset: 0 }
  private readonly resident = new Set<number>()
  visibleEnd = 0
  nextCursor = ''

  constructor(readonly key: string) {}

  append(page: NodeList) {
    this.resident.add(this.pages.length)
    this.pages.push({ offset: this.entries.length, cursor: this.nextCursor })
    for (const node of page.entries) {
      if (this.indices.has(node.id)) continue
      this.indices.set(node.id, this.entries.length)
      this.entries.push(node)
    }
    this.nextCursor = page.nextCursor === this.nextCursor ? '' : page.nextCursor
  }

  get(id: string) {
    const i = this.indices.get(id)
    const node = i === undefined ? undefined : this.entries[i]
    return node && 'kind' in node ? node : undefined
  }

  // Keep the first and continuation pages, the viewport and anything still interactive.
  trim(start: number, end: number, pinned: ReadonlySet<string>) {
    for (const index of this.resident) {
      if (this.resident.size <= cachedPages) break
      if (!index || index === this.pages.length - 1) continue
      const from = this.pages[index].offset
      const to = this.pages[index + 1].offset
      if (from < end && to > start) continue
      if (pinned.size && this.entries.slice(from, to).some(node => pinned.has(node.id))) continue
      for (let i = from; i < to; i++) this.entries[i] = { id: this.entries[i].id, page: index }
      this.resident.delete(index)
    }
  }

  // A changed boundary invalidates subsequent cursors. Resume from the new page.
  replaceFrom(index: number, page: NodeList) {
    const { offset, cursor } = this.pages[index]
    const end = this.pages[index + 1]?.offset ?? this.entries.length
    const sameIDs = end - offset === page.entries.length && page.entries.every((node, i) => this.entries[offset + i].id === node.id)
    if (sameIDs && (end === this.entries.length || page.nextCursor)) {
      this.entries.splice(offset, page.entries.length, ...page.entries)
      this.resident.add(index)
      if (end === this.entries.length) this.nextCursor = page.nextCursor
      else this.pages[index + 1].cursor = page.nextCursor
      return
    }
    for (const node of this.entries.splice(offset)) this.indices.delete(node.id)
    for (const i of this.resident) if (i >= index) this.resident.delete(i)
    this.pages.length = index
    this.nextCursor = cursor
    this.append(page)
  }
}

export const LibraryHistory = createContext<Map<string, LibraryPages> | null>(null)
