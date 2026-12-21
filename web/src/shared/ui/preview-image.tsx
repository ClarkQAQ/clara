import { useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import type { ImagePreview } from '../api/transfers'
import { decodeBlurHash } from '../lib/blurhash'
import './preview-image.css'

export function ImagePlaceholder({preview, className = '', fallback}: {
  preview: ImagePreview; className?: string; fallback?: ReactNode
}) {
  const {blurhash, imageWidth = 1, imageHeight = 1} = preview
  const ratio = imageWidth / imageHeight
  const width = Math.max(1, Math.round(24 * Math.min(1, ratio)))
  const height = Math.max(1, Math.round(24 * Math.min(1, 1 / ratio)))
  const canvas = useRef<HTMLCanvasElement>(null)
  const pixels = useMemo(() => blurhash && decodeBlurHash(blurhash, width, height), [blurhash, width, height])
  useLayoutEffect(() => {
    if (pixels) canvas.current?.getContext('2d')?.putImageData(new ImageData(pixels, width, height), 0, 0)
  }, [pixels, width, height])
  if (!pixels) return fallback
  return <span className={`image-blur ${className}`} aria-hidden="true"
    style={{'--image-ratio': ratio, '--image-width': imageWidth + 'px'} as CSSProperties}>
    <canvas ref={canvas} width={width} height={height} />
  </span>
}

export function PreviewImage({src, preview, alt = '', className, fallback, onError}: {
  src?: string; preview?: ImagePreview; alt?: string; className?: string; fallback?: ReactNode; onError?: () => void
}) {
  const [loaded, setLoaded] = useState('')
  const [failed, setFailed] = useState('')
  if (src && failed === src) return fallback
  const pending = preview?.blurhash && (!src || src !== loaded)
  return <>
    {pending ? <ImagePlaceholder preview={preview} className={className} fallback={fallback} /> : !src && fallback}
    {src && <img src={src} alt={alt} decoding="async" className={className}
      style={pending ? {display: 'none'} : undefined}
      onLoad={() => setLoaded(src)} onError={() => { setFailed(src); onError?.() }} />}
  </>
}
