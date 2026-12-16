import type { DesktopImageChunk } from './desktop-api'

export async function readDesktopImage(load: (offset: number) => Promise<DesktopImageChunk>): Promise<Blob> {
  const chunks: BlobPart[] = []
  let offset = 0
  for (;;) {
    const {data, mediaType, next} = await load(offset)
    const binary = atob(data)
    const bytes = new Uint8Array(binary.length)
    for (let i = 0; i < bytes.length; i++) bytes[i] = binary.charCodeAt(i)
    chunks.push(bytes)
    if (next === -1) return new Blob(chunks, {type: mediaType})
    if (!bytes.length || next !== offset + bytes.length) throw new Error('Invalid image offset')
    offset = next
  }
}
