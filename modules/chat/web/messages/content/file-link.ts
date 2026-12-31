import { useEffect, useRef } from 'react'
import { isAppPage } from '../../../../../web/src/app/routing/app-routes'
import { downloadResource, libraryRequest, prepareDownload } from '../../../../../web/src/shared/api/transfers'
import { checkHttpResponse } from '../../../../../web/src/shared/errors/errors'
import { localMarkdownPath } from '@clara/documents/web/editor/markdown-path'
import { filePreviewKind } from '@clara/documents/web/file-preview-types'
import { libraryFileID, libraryFilePathID } from '@clara/storage/web/library-id'
import { openLibraryFile, openLibraryFolder, type LibraryNode } from '@clara/storage/web/library-nodes'

type FileTarget = {query: Record<string, string>; fallback?: string}

export function fileTarget(path: string, fallback?: string): FileTarget {
  const id = libraryFilePathID(path)
  if (id) {
    // /files/<id>/<display name> may refer to a child of an attached folder.
    const child = path.split('/').slice(4).join('/')
    if (child) return {query: {shareId: id, relativePath: '/' + child}}
    return {query: {id}}
  }
  const share = /^\/shared\/([^/]+)(\/.*)?$/.exec(path)
  if (share && libraryFileID(share[1])) return {query: {shareId: share[1], relativePath: share[2] || '/'}}
  if (path.startsWith('/mnt/')) return {query: {path: path.slice(4)}}
  return {query: {path}, fallback}
}

export function markdownFileTarget(href: string) {
  if (href.startsWith('//') || /[?#]/.test(href)) return
  const path = localMarkdownPath(href, location.pathname)
  if (!path || path.endsWith('/') || isAppPage(path)) return
  if (/^\/(?:api|assets|\.well-known|debug)(?:\/|$)/.test(path) ||
      path === '/manifest.webmanifest' || path === '/service-worker.js') return
  return fileTarget(path, href)
}

async function openFile(source: HTMLElement, {query, fallback}: FileTarget, signal: AbortSignal) {
  const response = await libraryRequest('entry', query, {signal})
  if (signal.aborted) return
  if (fallback && !response.ok) return location.assign(fallback)
  const node: LibraryNode = await checkHttpResponse(response).json()
  if (signal.aborted) return
  const dialog = source.closest('dialog')
  if (node.kind === 'folder') {
    if (fallback) return location.assign(fallback)
    dialog?.requestClose()
    openLibraryFolder(node.id)
    return
  }
  let grant
  if (node.kind !== 'skill' && node.kind !== 'page' && node.kind !== 'memory') {
    const target = {kind: 'library', entryId: node.id, name: node.name} as const
    grant = await prepareDownload(target, 'preview', signal)
    if (signal.aborted) return
    if (!filePreviewKind(grant.contentType)) return downloadResource(target, signal)
  }
  dialog?.requestClose()
  openLibraryFile(node, grant)
}

export function useOpenFileLink(report: (error: unknown) => void) {
  const pending = useRef<AbortController>(null)
  useEffect(() => () => pending.current?.abort(), [])
  return (source: HTMLElement, target: FileTarget) => {
    pending.current?.abort()
    const request = new AbortController()
    pending.current = request
    void openFile(source, target, request.signal).catch(error => {
      if (!request.signal.aborted) report(error)
    })
  }
}
