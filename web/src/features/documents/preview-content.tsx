import { Component, lazy, useMemo, type ReactNode } from 'react'
import { checkHttpResponse } from '../../shared/errors/errors'
import type { FilePreviewGrant } from '../../shared/api/transfers'
import { readUTF8 } from './formats/file-format-text'
import { filePreviewKind, isMediaPreview, type FilePreviewKind } from './file-preview-types'
import './file-preview.css'

export type Report = (error: unknown) => void
export type PreviewContent = {grant: FilePreviewGrant; data?: ArrayBuffer; error?: string}

export const FileFormatContent = lazy(() => import('./formats/file-format-content'))

export class FilePreviewBoundary extends Component<{children: ReactNode; fallback: ReactNode}, {failed: boolean}> {
  state = {failed: false}

  static getDerivedStateFromError() {
    return {failed: true}
  }

  render() {
    return this.state.failed ? this.props.fallback : this.props.children
  }
}

function previewByteLimit(kind: FilePreviewKind) {
  switch (kind) {
    case 'docx': case 'xlsx': case 'pptx': return 24 * 1024 * 1024
    case 'pdf': return 48 * 1024 * 1024
    default: return 4 * 1024 * 1024
  }
}

export async function readPreview(grant: FilePreviewGrant, signal: AbortSignal): Promise<PreviewContent> {
  const kind = filePreviewKind(grant.contentType)
  if (!kind || isMediaPreview(kind)) return {grant}
  if (grant.size > previewByteLimit(kind)) return {grant, error: '文件过大，无法在此预览'}
  const response = await fetch(grant.url, {signal, credentials: 'omit'})
  checkHttpResponse(response, '无法读取文件')
  return {grant, data: await response.arrayBuffer()}
}

export function useHTMLSource(data?: ArrayBuffer) {
  return useMemo(() => {
    if (!data) return
    try { return readUTF8(data).text } catch { return undefined }
  }, [data])
}

export function PreviewError({message, retry}: {message: string; retry: () => void}) {
  return <div className="file-preview-state" role="status">
    <span>{message}</span><button type="button" className="chip" onClick={retry}>重试</button>
  </div>
}
