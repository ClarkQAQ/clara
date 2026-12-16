import { expect, test } from 'bun:test'
import { readDesktopImage } from './src/desktop-image-data'

test('joins separately padded device image chunks by byte offset', async () => {
  const offsets: number[] = []
  const image = await readDesktopImage(async offset => {
    offsets.push(offset)
    return offset === 0 ? {data: 'iQ==', mediaType: 'image/png', next: 1}
      : {data: 'UE5H', mediaType: 'image/png', next: -1}
  })
  expect(offsets).toEqual([0, 1])
  expect(image.type).toBe('image/png')
  expect(await image.bytes()).toEqual(new Uint8Array([137, 80, 78, 71]))
})

test('fails incomplete or interrupted device image loads', async () => {
  await expect(readDesktopImage(async () => ({data: 'AQ==', mediaType: 'image/png', next: 0}))).rejects.toThrow('offset')
  await expect(readDesktopImage(async offset => {
    if (offset === 1) throw new Error('offline')
    return {data: 'AQ==', mediaType: 'image/png', next: 1}
  })).rejects.toThrow('offline')
})
