import { useEffect, useMemo, useRef, useState } from 'react'
import { AttachmentCard } from './composer-attachment-card'
import { desktopCall, type DesktopAttachment } from './desktop-api'
import { readDesktopImage } from './desktop-image-data'
import { Dialog } from './dialog'
import { ImageCanvas } from './image-canvas'

export type DesktopImageSource = File | {name: string; deviceId: string; sessionId: string; turnId: string; hash: string}

function useDesktopImage(file: DesktopImageSource | undefined, thumbnail: boolean) {
  const [url, setURL] = useState<string>()
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    setURL(undefined)
    setFailed(false)
    if (!file) return
    const controller = new AbortController()
    const {signal} = controller
    let url: string | undefined
    async function load(source: DesktopImageSource) {
      const blob = source instanceof File ? source : await readDesktopImage(offset =>
        desktopCall(source.deviceId, 'attachment_read', {
          session_id: source.sessionId, turn_id: source.turnId, hash: source.hash, offset, thumbnail,
        }, signal))
      if (signal.aborted) return
      url = URL.createObjectURL(blob)
      setURL(url)
    }
    void load(file).catch(() => { if (!signal.aborted) setFailed(true) })
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [file, thumbnail, attempt])
  return {url, failed, fail: () => setFailed(true), retry: () => setAttempt(current => current + 1)}
}

export function DesktopImagePreview({file, close}: {file: DesktopImageSource; close: () => void}) {
  const [actions, setActions] = useState<HTMLSpanElement | null>(null)
  const {url, failed, fail, retry} = useDesktopImage(file, false)
  return <Dialog title={file.name} titleHint close={close} className="desktop-image-preview" headerActions={<span ref={setActions} />}>
    {failed ? <div className="file-preview-state" role="status">无法预览图片<button className="chip" type="button" onClick={retry}>重试</button></div>
      : url ? <ImageCanvas src={url} name={file.name} actions={actions} onError={fail} />
      : <div className="file-preview-state" role="status">正在加载图片…</div>}
  </Dialog>
}

type ImageContext = {
  deviceId: string
  sessionId: string
  turnId?: string
  preview: (file: DesktopImageSource) => void
}

function DesktopImageCard({file, deviceId, sessionId, turnId, preview}: ImageContext & {file: File | DesktopAttachment}) {
  const ref = useRef<HTMLLIElement>(null)
  const [visible, setVisible] = useState(false)
  const local = file instanceof File ? file : undefined
  const hash = file instanceof File ? '' : file.hash
  const name = file instanceof File ? file.name : file.filename
  const source = useMemo(() => local ?? (turnId ? {deviceId, sessionId, turnId, hash, name} : undefined),
    [local, deviceId, sessionId, turnId, hash, name])
  const {url} = useDesktopImage(visible || local ? source : undefined, true)
  useEffect(() => {
    if (local || !source || !ref.current || visible) return
    if (typeof IntersectionObserver === 'undefined') {
      setVisible(true)
      return
    }
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) setVisible(true)
    }, {rootMargin: '160px'})
    observer.observe(ref.current)
    return () => observer.disconnect()
  }, [local, source, visible])

  return <AttachmentCard ref={ref} name={name} kind="image" thumbnail={url} onPreview={source ? button => {
    button.focus({preventScroll: true})
    preview(source)
  } : undefined} />
}

export function DesktopImages({files, ...context}: ImageContext & {files: (DesktopAttachment | File)[]}) {
  return <ul className="composer-file-cards desktop-images" role="list" aria-label="附件">
    {files.map((file, index) => <DesktopImageCard key={(file instanceof File ? file.name : file.hash) + ':' + index}
      file={file} {...context} />)}
  </ul>
}
