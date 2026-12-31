import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { libraryRequest, type ImagePreview } from '../../../../web/src/shared/api/transfers'
import { PreviewImage } from '../../../../web/src/shared/ui/preview-image'
import { NodeIcon } from './library-node-icon'

type ImageFile = ImagePreview & {id: string; kind: string; imageRevision?: string}

type PendingImage = {
  controller: AbortController
  listeners: Set<(url: string) => void>
  url?: string
  start: () => void
}

// Share in-flight work between cards and stacks. Keep recent small images for reverse scrolling.
function createThumbnails() {
  const images = new Map<string, PendingImage>()
  const queue = new Set<PendingImage>()
  let active = 0
  function run() {
    while (active < 4 && queue.size) {
      const image = queue.values().next().value!
      queue.delete(image)
      active++
      image.start()
    }
  }
  function dispose(image: PendingImage) {
    queue.delete(image)
    image.controller.abort()
    if (image.url) URL.revokeObjectURL(image.url)
  }
  function subscribe(file: ImageFile, trashId: string, receive: (url: string) => void) {
    const key = file.imageRevision || file.id
    let image = images.get(key)
    if (!image) {
      const controller = new AbortController()
      const entry: PendingImage = {
        controller,
        listeners: new Set(),
        start: () => {
          const query: Record<string, string> = trashId ? { id: file.id, trashId } : { id: file.id }
          void libraryRequest('thumbnail', query, {signal: controller.signal}).then(async response => {
            if (!response.ok || !response.headers.get('content-type')?.startsWith('image/')) return
            const blob = await response.blob()
            if (controller.signal.aborted) return
            entry.url = URL.createObjectURL(blob)
          }).catch(() => {}).finally(() => {
            if (images.get(key) === entry) {
              for (const listener of entry.listeners) listener(entry.url ?? '')
              if (!entry.url) images.delete(key)
            }
            active--
            run()
          })
        },
      }
      queue.add(entry)
      image = entry
    }
    images.delete(key)
    images.set(key, image)
    image.listeners.add(receive)
    if (image.url) receive(image.url)
    run()
    return () => {
      image.listeners.delete(receive)
      if (image.listeners.size || images.get(key) !== image) return
      if (!image.url) {
        images.delete(key)
        dispose(image)
      }
      if (images.size > 96) {
        for (const [id, candidate] of images) {
          if (candidate.listeners.size) continue
          dispose(candidate)
          images.delete(id)
          if (images.size <= 96) break
        }
      }
    }
  }
  return { subscribe, clear() {
    for (const image of images.values()) dispose(image)
    images.clear()
  } }
}

export function useThumbnails(active = true) {
  const [images] = useState(createThumbnails)
  useLayoutEffect(() => () => images.clear(), [images, active])
  return images
}

export type Thumbnails = ReturnType<typeof createThumbnails>

export function Thumbnail({file, trashId = '', images}: {file: ImageFile; trashId?: string; images: Thumbnails}) {
  const [src, setSrc] = useState<string>()
  useEffect(() => images.subscribe(file, trashId, setSrc), [file.id, file.imageRevision, trashId, images])
  const icon = <NodeIcon kind="image" />
  return src === '' ? icon : <PreviewImage src={src} preview={file} fallback={icon} />
}

export function LibraryThumbnail({file, images, className}: {file: ImageFile; images: Thumbnails; className: string}) {
  const ref = useRef<HTMLSpanElement>(null)
  const [visible, setVisible] = useState(false)
  useEffect(() => {
    if (!ref.current || file.kind !== 'image') return
    const observer = new IntersectionObserver(([entry]) => setVisible(entry.isIntersecting), {rootMargin: '96px'})
    observer.observe(ref.current)
    return () => observer.disconnect()
  }, [file.kind])

  return <span ref={ref} className={className}>
    {visible && file.kind === 'image'
      ? <Thumbnail key={file.imageRevision || file.id} file={file} images={images} />
      : <NodeIcon kind={file.kind} />}
  </span>
}
