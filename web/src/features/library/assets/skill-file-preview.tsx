import { nameOf } from './asset-format'
import type { useSkillFile } from './use-skill-file'
import { lazy, Suspense } from 'react'
import { File as FileIcon } from 'lucide-react'
import { filePreviewKind, mediaPreviewHint } from '../../documents/file-preview-types'
import { ImageCanvas } from '../../documents/media/image-canvas'
import { FileMediaContent } from '../../documents/media/file-media'

const FileFormatContent = lazy(() => import('../../documents/formats/file-format-content'))

export function SkillFilePreview({binary, zoomActions, setIssue}: {
  binary: NonNullable<ReturnType<typeof useSkillFile>['binary']>
  zoomActions: HTMLSpanElement | null
  setIssue: (message: string) => void
}) {
  const selection = binary.path
  const media = mediaPreviewHint(selection, binary.blob.type) || filePreviewKind(binary.blob.type)
  return (
    media === 'image' ? (
      <ImageCanvas key={binary.url} src={binary.url} name={selection} actions={zoomActions}
        onError={() => setIssue('无法预览图片')} />
    ) : media === 'audio' || media === 'video' ? (
      <FileMediaContent
        kind={media}
        name={selection}
        source={{ url: binary.url, size: binary.blob.size }}
        onError={() => setIssue('无法预览此媒体')}
      />
    ) : binary.data && media ? (
      <Suspense fallback={<p role="status">正在打开文件…</p>}>
        <FileFormatContent kind={media} name={selection} data={binary.data} editable={false} onDraft={() => {}} />
      </Suspense>
    ) : (
      <div className="node-empty">
        <FileIcon />
        <p>无法预览</p>
        <a href={binary.url} download={nameOf(selection)}>
          下载文件
        </a>
      </div>
    )
  )
}
