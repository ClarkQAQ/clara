import { useEffect, useState } from 'react'
import { CodeXml, Folder } from 'lucide-react'
import type { ImagePreview } from '../../../../web/src/shared/api/transfers'
import { Thumbnail, type Thumbnails } from './library-thumbnail'
import { libraryJSON, mutation, type LibraryNode } from '../library-nodes'
import { LibraryName } from '../library-name'
import { NodeIcon } from './library-node-icon'

export type GridFile = ImagePreview & {
  id: string
  name: string
  kind: string
  title?: string
  description?: string
  imageRevision?: string
  sharing?: LibraryNode['sharing']
}

type Preview = GridFile & { cover?: GridFile[] }

export function useGridPreviews(files: GridFile[], trash: boolean) {
  const [previews, setPreviews] = useState<Record<string, Preview>>({})
  const ids = files.filter(file => trash || file.kind === 'folder').map(file => file.id).join(',')
  useEffect(() => {
    if (!ids) {
      setPreviews({})
      return
    }
    const visible = ids.split(',')
    const missing = visible.filter(id => !previews[id])
    if (!missing.length) return
    const request = new AbortController()
    const body = trash ? {trashIds: missing} : {ids: missing}
    void libraryJSON<Record<string, Preview>>('grid-previews', {}, {
      ...mutation('POST', body), signal: request.signal,
    }).then(result => {
      if (request.signal.aborted) return
      const next: Record<string, Preview> = {}
      for (const id of visible) {
        const item = result[id] ?? previews[id]
        if (item) next[id] = item
      }
      setPreviews(next)
    }).catch(() => {})
    return () => request.abort()
  }, [ids, trash])
  return previews
}

type PictureProps = {file: GridFile; trashId: string; images: Thumbnails}

function Sheet({file}: {file: GridFile}) {
  if (['page', 'memory', 'skill'].includes(file.kind)) {
    return <span className="grid-sheet">
      <strong>{file.title || file.name}</strong>
      {file.description && <span>{file.description}</span>}
    </span>
  }
  const code = /\.(?:[cm]?[jt]sx?|go|rs|py|rb|java|[ch](?:pp)?|php|swift|kt|sh|vue|html?|css|sql|json|ya?ml|toml|xml)$/i.test(file.name)
  return <span className="grid-sheet grid-symbol">{code ? <CodeXml /> : <NodeIcon kind={file.kind} />}</span>
}

function Artwork(props: PictureProps) {
  return props.file.kind === 'image'
    ? <Thumbnail key={props.file.imageRevision || props.file.id} {...props} />
    : <Sheet file={props.file} />
}

export function GridPreview({file, images, preview, trashId}: PictureProps & {preview?: Preview}) {
  const item = preview ?? file
  const folder = file.kind === 'folder'
  const name = file.title || file.name
  return <>
    <span className="grid-surface" aria-hidden="true">
      {folder ? preview?.cover?.length
        ? <span className="grid-stack">{preview.cover.map(child => (
          <span key={child.id}><Artwork file={child} images={images} trashId={trashId} /></span>
        ))}</span>
        : <Folder className="grid-folder" strokeWidth={1.6} />
        : trashId && !preview ? <NodeIcon kind={file.kind} />
        : <Artwork file={item} images={images} trashId={trashId} />}
    </span>
    <span className="grid-caption">{folder && <Folder aria-hidden="true" />}<LibraryName name={name} sharing={file.sharing} /></span>
  </>
}
