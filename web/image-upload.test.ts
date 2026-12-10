import { expect, test } from 'bun:test'
import { prepareImageUpload } from './src/image-upload'

const png = Uint8Array.fromBase64('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a0uoAAAAASUVORK5CYII=')
const gif = Uint8Array.fromBase64('R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7')
const animatedGIF = new Uint8Array([...gif.subarray(0, -1), ...gif.subarray(27)])
const animatedPNG = new Uint8Array([
  ...png.subarray(0, 33), 0, 0, 0, 8, 97, 99, 84, 76, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, ...png.subarray(33),
])
const animatedWebP = new Uint8Array([...new TextEncoder().encode('RIFF\0\0\0\0WEBPVP8X\x0a\0\0\0'), 2])

test('preserves supported input bytes and identifies images without browser MIME metadata', async () => {
  const input = new File([png], 'screenshot.PNG', {type: 'image/png'})
  expect(await prepareImageUpload(input, 'cloud-chat')).toBe(input)

  const unnamed = new File([png], 'screenshot')
  const identified = await prepareImageUpload(unnamed, 'desktop-chat', undefined, true)
  expect([identified.name, identified.type, new Uint8Array(await identified.arrayBuffer())]).toEqual(['screenshot.png', 'image/png', png])

  const tiff = new Uint8Array([0x49, 0x49, 0x2a, 0, 8, 0, 0, 0])
  const namedTIFF = await prepareImageUpload(new File([tiff], 'scan'), 'cloud-chat')
  expect([namedTIFF.name, namedTIFF.type, new Uint8Array(await namedTIFF.arrayBuffer())]).toEqual(['scan.tiff', 'image/tiff', tiff])

  const document = new File(['A pasted note'], 'png', {type: 'text/plain'})
  expect(await prepareImageUpload(document, 'cloud-chat')).toBe(document)
  await expect(prepareImageUpload(document, 'avatar', undefined, true)).rejects.toThrow('请选择图片文件')
})

test('converts unsupported image variants according to the upload destination', async () => {
  const apng = new File([animatedPNG], 'loop.png', {type: 'image/png'})
  const webp = new File([animatedWebP], 'loop.webp', {type: 'image/webp'})
  const gif = new File([animatedGIF], 'loop.gif', {type: 'image/gif'})
  expect(await prepareImageUpload(apng, 'wiki')).toBe(apng)
  expect(await prepareImageUpload(webp, 'sticker')).toBe(webp)
  expect(await prepareImageUpload(gif, 'cloud-chat')).toBe(gif)

  await withCanvas(255, async () => {
    expect((await prepareImageUpload(apng, 'cloud-chat')).name).toBe('loop.jpg')
    expect((await prepareImageUpload(webp, 'cloud-chat')).name).toBe('loop.jpg')
    expect((await prepareImageUpload(gif, 'desktop-chat')).name).toBe('loop.jpg')
  })
})

test('keeps transparency during conversion and stops when cancelled during decode', async () => {
  const svg = new File(['<svg xmlns="http://www.w3.org/2000/svg"/>'], 'logo.svg')
  await withCanvas(0, async () => {
    const output = await prepareImageUpload(svg, 'wiki')
    expect([output.name, output.type]).toEqual(['logo.png', 'image/png'])
  })

  const controller = new AbortController()
  await withCanvas(255, async () => {
    await expect(prepareImageUpload(svg, 'cloud-chat', controller.signal)).rejects.toThrow('cancelled')
  }, () => controller.abort(new Error('cancelled')))

  await withCanvas(255, async () => {
    await expect(prepareImageUpload(svg, 'wiki')).rejects.toThrow('无法转换图片')
  }, () => { throw new Error('Invalid image') })
})

async function withCanvas(alpha: number, run: () => Promise<void>, decode = () => {}) {
  const originals = Object.getOwnPropertyDescriptors(globalThis)
  class TestImage {
    naturalWidth = 1
    naturalHeight = 1
    async decode() { decode() }
    removeAttribute() {}
  }
  const canvas = {
    getContext: () => ({drawImage() {}, getImageData: () => ({data: new Uint8ClampedArray([0, 0, 0, alpha])})}),
    toBlob: (receive: BlobCallback, type: string) => receive(new Blob([png], {type})),
  }
  Object.defineProperties(globalThis, {
    Image: {configurable: true, value: TestImage},
    document: {configurable: true, value: {createElement: () => canvas}},
  })
  try {
    await run()
  } finally {
    for (const key of ['Image', 'document']) {
      if (originals[key]) Object.defineProperty(globalThis, key, originals[key])
      else Reflect.deleteProperty(globalThis, key)
    }
  }
}
