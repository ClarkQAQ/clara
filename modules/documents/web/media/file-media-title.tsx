import { t } from '../../../../web/src/shared/i18n'
import type { MouseEventHandler } from 'react'

export type MediaPreviewAction = MouseEventHandler<HTMLButtonElement>

export function FileMediaTitle({name, video, onPreview}: {name: string; video?: boolean; onPreview?: MediaPreviewAction}) {
  const className = video ? 'file-video-title' : 'file-preview-name'
  if (!onPreview) return <span className={className} title={name} aria-hidden={video}>{name}</span>
  return <button type="button" className={className} aria-label={t('documents.preview', { name })} title={name} onClick={event => {
    event.stopPropagation()
    onPreview(event)
  }}>{name}</button>
}
