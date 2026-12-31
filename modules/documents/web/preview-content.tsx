import { downloadRequest } from '../../../web/src/shared/api/transfer-idle'
import { locale, t } from '../../../web/src/shared/i18n'
import { Component, lazy, useMemo, type ReactNode } from 'react'
import { getLimits } from '../../../web/src/shared/api/limits'
import { checkHttpResponse } from '../../../web/src/shared/errors/errors'
import type { FilePreviewGrant } from '../../../web/src/shared/api/transfers'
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
  const limits = getLimits()
  switch (kind) {
    case 'docx': case 'xlsx': case 'pptx': return limits.office_bytes
    case 'pdf': return limits.pdf_bytes
    default: return limits.text_bytes
  }
}

export async function readPreview(grant: FilePreviewGrant, signal: AbortSignal): Promise<PreviewContent> {
  const kind = filePreviewKind(grant.contentType)
  if (!kind || isMediaPreview(kind)) return {grant}
  const limit = previewByteLimit(kind)
  if (grant.size > limit) return {grant, get error() {
    return t('documents.previewLimit', { limit: limit.toLocaleString(locale()) })
  }}
  const response = await downloadRequest(grant.url, {signal, credentials: 'omit'})
  checkHttpResponse(response, () => t('documents.readError'))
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
    <span>{message}</span><button type="button" className="chip" onClick={retry}>{t('common.retry')}</button>
  </div>
}
