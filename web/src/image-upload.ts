import { DisplayError } from './errors'

export const imageUploadAccept = 'image/*,.avif,.heic,.heif,.heics,.heifs,.tif,.tiff,.jxl'

type UploadDestination = 'cloud-chat' | 'desktop-chat' | 'wiki' | 'avatar' | 'sticker'
type ImageLimits = {maxBytes?: number; maxDimension?: number; maxPixels?: number}

const commonTypes = new Set(['image/jpeg', 'image/png', 'image/gif', 'image/webp'])
const mimeByExtension: Record<string, string> = {
  avif: 'image/avif', bmp: 'image/bmp', gif: 'image/gif', heic: 'image/heic', heics: 'image/heic',
  heif: 'image/heif', heifs: 'image/heif', ico: 'image/x-icon', jpeg: 'image/jpeg', jpg: 'image/jpeg',
  jxl: 'image/jxl', png: 'image/png', svg: 'image/svg+xml', tif: 'image/tiff', tiff: 'image/tiff', webp: 'image/webp',
}
const extensionByMime: Record<string, string> = {
  'image/jpeg': 'jpg', 'image/png': 'png', 'image/gif': 'gif', 'image/webp': 'webp',
  'image/bmp': 'bmp', 'image/tiff': 'tiff',
}
const limits: Record<UploadDestination, ImageLimits> = {
  'cloud-chat': {maxBytes: 16 << 20, maxPixels: 16_000_000},
  // The Desktop ACP input limit is 16 MiB of base64 per image.
  'desktop-chat': {maxBytes: 12 << 20, maxPixels: 64_000_000},
  wiki: {},
  avatar: {maxBytes: 5 << 20, maxDimension: 4096},
  sticker: {maxDimension: 8192, maxPixels: 32 << 20},
}

export async function prepareImageUpload(file: File, destination: UploadDestination, signal?: AbortSignal, requireImage = false): Promise<File> {
  signal?.throwIfAborted()
  const prefix = new Uint8Array(await file.slice(0, 256).arrayBuffer())
  const detected = imageType(prefix)
  const extension = /\.([^.]+)$/.exec(file.name)?.[1].toLowerCase() ?? ''
  const declared = file.type.split(';', 1)[0]
  const knownExtension = Object.hasOwn(mimeByExtension, extension) ? mimeByExtension[extension] : undefined
  const mime = detected || (declared.startsWith('image/') ? declared : knownExtension)
  signal?.throwIfAborted()
  if (!mime) {
    if (requireImage) throw new DisplayError('请选择图片文件')
    return file
  }

  const chat = destination === 'cloud-chat' || destination === 'desktop-chat'
  const supported = commonTypes.has(mime) || (chat && mime === 'image/bmp') || (destination === 'cloud-chat' && mime === 'image/tiff')
  if (detected && supported) {
    const animated = chat && await isUnsupportedAnimation(file, mime, prefix, destination === 'desktop-chat')
    signal?.throwIfAborted()
    if (!animated) return withImageType(file, mime)
  }

  let source: HTMLImageElement | ImageBitmap | undefined
  try {
    const typed = file.type === mime ? file : file.slice(0, file.size, mime)
    source = await decodeImage(typed, signal)
    signal?.throwIfAborted()
    const body = await encodeImage(source, limits[destination], signal)
    return withImageType(file, body.type, body)
  } catch {
    signal?.throwIfAborted()
    throw new DisplayError('无法转换图片，请尝试另存为 PNG 或 JPEG')
  } finally {
    if (source && 'close' in source) source.close()
    else source?.removeAttribute('src')
  }
}

function withImageType(file: File, mime: string, body: Blob = file): File {
  const extension = /\.([^.]+)$/.exec(file.name)?.[1].toLowerCase() ?? ''
  const name = mimeByExtension[extension] === mime
    ? file.name
    : `${file.name.replace(/\.[^.]*$/, '').replace(/\.+$/, '').trim() || '图片'}.${extensionByMime[mime]}`
  if (body === file && name === file.name && mime === file.type) return file
  return new File([body], name, {type: mime, lastModified: file.lastModified})
}

function imageType(data: Uint8Array): string | undefined {
  const header = new TextDecoder('latin1').decode(data)
  if (data[0] === 0xff && data[1] === 0xd8 && data[2] === 0xff) return 'image/jpeg'
  if (data[0] === 0x89 && header.slice(1, 8) === 'PNG\r\n\x1a\n') return 'image/png'
  if (header.startsWith('GIF87a') || header.startsWith('GIF89a')) return 'image/gif'
  if (header.startsWith('RIFF') && header.slice(8, 12) === 'WEBP') return 'image/webp'
  if (data.length >= 14 && header.startsWith('BM') && data.slice(6, 10).every(byte => byte === 0)) return 'image/bmp'
  if (header.startsWith('II\x2a\0') || header.startsWith('MM\0\x2a')) return 'image/tiff'
  if (header.startsWith('\0\0\x01\0')) return 'image/x-icon'
  if (data.length >= 16 && header.slice(4, 8) === 'ftyp') {
    const boxEnd = Math.min(new DataView(data.buffer).getUint32(0), data.length)
    const brands = [header.slice(8, 12)]
    for (let offset = 16; offset + 4 <= boxEnd; offset += 4) brands.push(header.slice(offset, offset + 4))
    if (brands.some(brand => brand === 'avif' || brand === 'avis')) return 'image/avif'
    if (brands.some(brand => /^(heic|heix|hevc|hevx|heim|heis|hevm|hevs)$/.test(brand))) return 'image/heic'
    if (brands.some(brand => brand === 'mif1' || brand === 'msf1')) return 'image/heif'
  }
}

async function isUnsupportedAnimation(file: File, mime: string, prefix: Uint8Array, desktop: boolean) {
  switch (mime) {
    case 'image/png': {
      const chunks = new DataView(await file.arrayBuffer())
      for (let offset = 8; offset + 12 <= chunks.byteLength;) {
        const type = chunks.getUint32(offset + 4)
        if (type === 0x6163544c) return true // acTL
        if (type === 0x49444154) return false // IDAT
        offset += chunks.getUint32(offset) + 12
      }
      return false
    }
    case 'image/webp':
      return String.fromCharCode(...prefix.subarray(12, 16)) === 'VP8X' && (prefix[20] & 0x02) !== 0
    case 'image/gif':
      return desktop && hasMultipleGIFFrames(new Uint8Array(await file.arrayBuffer()))
    default:
      return false
  }
}

function gifColorTableSize(flags: number) {
  return flags & 0x80 ? 3 * (2 << (flags & 7)) : 0
}

function hasMultipleGIFFrames(data: Uint8Array) {
  let offset = 13 + gifColorTableSize(data[10])
  let frames = 0
  while (offset < data.length) {
    const block = data[offset++]
    if (block === 0x2c) {
      if (++frames === 2) return true
      offset += 10 + gifColorTableSize(data[offset + 8])
    } else if (block === 0x21) {
      offset++
    } else {
      return false
    }
    while (offset < data.length) {
      const size = data[offset++]
      if (!size) break
      offset += size
    }
  }
  return false
}

async function decodeImage(file: Blob, signal?: AbortSignal) {
  const image = new Image()
  const url = URL.createObjectURL(file)
  try {
    image.src = url
    await image.decode()
    return image
  } catch (reason) {
    signal?.throwIfAborted()
    if (!/^image\/hei[cf](?:-sequence)?$/.test(file.type)) throw reason
    const {heicTo} = await import('heic-to/csp')
    signal?.throwIfAborted()
    return await heicTo({blob: file, type: 'bitmap'})
  } finally {
    URL.revokeObjectURL(url)
  }
}

async function encodeImage(source: HTMLImageElement | ImageBitmap, limits: ImageLimits, signal?: AbortSignal) {
  const width = 'naturalWidth' in source ? source.naturalWidth : source.width
  const height = 'naturalHeight' in source ? source.naturalHeight : source.height
  if (!width || !height) throw new Error('Image has no pixels')

  let ratio = Math.min(1, (limits.maxDimension ?? Infinity) / Math.max(width, height),
    Math.sqrt((limits.maxPixels ?? Infinity) / (width * height)))
  const canvas = document.createElement('canvas')
  const context = canvas.getContext('2d', {willReadFrequently: true})
  if (!context) throw new Error('Canvas is unavailable')

  try {
    for (;;) {
      signal?.throwIfAborted()
      canvas.width = Math.max(1, Math.floor(width * ratio))
      canvas.height = Math.max(1, Math.floor(height * ratio))
      context.drawImage(source, 0, 0, canvas.width, canvas.height)
      const pixels = context.getImageData(0, 0, canvas.width, canvas.height).data
      const mime = hasTransparency(pixels) ? 'image/png' : 'image/jpeg'
      const body = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, mime, 0.9))
      signal?.throwIfAborted()
      if (body && body.type === mime && body.size <= (limits.maxBytes ?? Infinity)) return body
      if (canvas.width === 1 && canvas.height === 1) throw new Error('Image could not be encoded')
      ratio *= 0.8
    }
  } finally {
    canvas.width = canvas.height = 1
  }
}

function hasTransparency(pixels: Uint8ClampedArray) {
  for (let offset = 3; offset < pixels.length; offset += 4) {
    if (pixels[offset] < 255) return true
  }
  return false
}
