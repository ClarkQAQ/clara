import {expect, test} from 'bun:test'
import {mergeTrashPages} from './src/library-trash-pages'

const entry = (id: string, deletedAt: bigint) => ({id, deletedAt})

test('trash keeps the existing prefix while an exhausted stream loads its next page', () => {
  const first = entry('file-1', 4n)
  const second = entry('file-2', 3n)
  const third = entry('file-3', 2n)
  const page = entry('page-1', 1n)
  const knowledge = {items: [page], hasMore: false}

  expect(mergeTrashPages({items: [first, second], hasMore: true}, knowledge)).toEqual({items: [first, second], next: 'files'})
  expect(mergeTrashPages({items: [first, second, third], hasMore: false}, knowledge)).toEqual({items: [first, second, third, page]})
})

test('trash waits for both sources and preserves source order on timestamp ties', () => {
  const files = {items: [entry('file-2', 3n), entry('file-1', 3n)], hasMore: false}
  const first = entry('page-1', 4n)
  const second = entry('page-2', 3n)

  expect(mergeTrashPages(files, {items: [], hasMore: true})).toEqual({items: [], next: 'knowledge'})
  expect(mergeTrashPages(files, {items: [first], hasMore: true})).toEqual({items: [first], next: 'knowledge'})
  expect(mergeTrashPages(files, {items: [first, second], hasMore: false})).toEqual({items: [first, ...files.items, second]})
})
