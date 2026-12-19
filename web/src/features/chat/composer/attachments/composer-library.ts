import { useEffect, useRef, useState } from 'react'
import { api } from '../../../../shared/api/api'
import { skillPart, type InlineReferencePart } from '../editor/composer-content'
import { useErrorReporter } from '../../../../shared/errors/error-provider'
import { DisplayError } from '../../../../shared/errors/errors'
import type { ComposerAttachment } from '../home-composer-draft'
import { isPackKind } from '../../../library/library-api'
import { libraryAttachment, libraryJSON, libraryNodeTitle, librarySearchDescription, projectAttachment, type LibraryNode } from '../../../library/library-nodes'

export type ComposerLibrarySelection = {
  parts: InlineReferencePart[]
  attachments: ComposerAttachment[]
}

export function isChatReference(node: LibraryNode) {
  return node.kind === 'skill' || node.kind === 'space' || node.kind === 'page'
}

type FileResult = {title: string; description: string; kind: string; attachment: ComposerAttachment}

export function listComposerFiles(term: string, cursor: string, signal: AbortSignal, parentId = 'root', limit?: number) {
  const filters: Record<string, string> = term ? {onlyAttachments: '1', q: term} : {parentId}
  if (cursor) filters.cursor = cursor
  if (limit) filters.limit = String(limit)
  return libraryJSON<{entries: LibraryNode[]; nextCursor: string}>('entries', filters, {signal})
}

export function isComposerFile(node: LibraryNode) {
  return !node.hidden && !isChatReference(node) && !isPackKind(node.kind) && !(node.kind === 'folder' && node.scope)
}

export function composerFileResults(nodes: LibraryNode[]): FileResult[] {
  return nodes.filter(isComposerFile).map(node => ({
    title: libraryNodeTitle(node), kind: node.kind, attachment: libraryAttachment(node),
    description: librarySearchDescription(node),
  }))
}

export async function searchComposerFiles(term: string, projectFolder: string | undefined, cursor: string, limit: number, signal: AbortSignal) {
  if (projectFolder) {
    const result = await api.listFiles({path: projectFolder, term, cursor, limit}, {signal})
    const items = result.files.filter(file => !file.directory || file.entryId).map(file => {
      const attachment = projectAttachment(file)
      return {
        title: attachment.name, kind: file.directory ? 'folder' : 'file', attachment,
        description: file.path.slice(0, file.path.lastIndexOf('/')) || '/',
      }
    })
    return {items, cursor: result.nextCursor}
  }
  const page = await listComposerFiles(term, cursor, signal, 'root', limit)
  return {items: composerFileResults(page.entries), cursor: page.nextCursor}
}

export async function resolveSelection(nodes: LibraryNode[], signal: AbortSignal): Promise<ComposerLibrarySelection> {
  const attachments = nodes.filter(node => !isChatReference(node)).map(libraryAttachment)
  const references = nodes.filter(isChatReference)
  if (!references.length) return {parts: [], attachments}
  const entryIds = [...new Set(references.map(node => node.id))]
  const result = await api.resolveComposerReferences({entryIds}, {signal})
  const skills = new Map(result.skills.map(skill => [skill.entryId, skillPart(skill)]))
  const wiki = new Map(result.wiki.map(({spaceId, pageId, title, description, spaceName}) =>
    [spaceId + '/' + pageId, {spaceId, pageId, title, description, spaceName}]))
  const parts = references.map((node): InlineReferencePart => {
    if (node.kind === 'skill') {
      const skill = skills.get(node.id)
      if (skill) return skill
    } else {
      const value = wiki.get(node.spaceId + '/' + (node.pageId ?? ''))
      if (value) return {case: 'wiki', value}
    }
    throw new DisplayError('无法引用「' + libraryNodeTitle(node) + '」')
  })
  return {parts, attachments}
}

export function useComposerLibrary(pick: (selection: ComposerLibrarySelection) => void, scope?: string) {
  const report = useErrorReporter()
  const [busy, setBusy] = useState(false)
  const pending = useRef<AbortController>(undefined)
  useEffect(() => {
    setBusy(false)
    return () => {
      pending.current?.abort()
      pending.current = undefined
    }
  }, [scope])

  async function submit(nodes: LibraryNode[]) {
    if (pending.current) return
    const controller = new AbortController()
    pending.current = controller
    setBusy(true)
    try {
      const result = await resolveSelection(nodes, controller.signal)
      if (!controller.signal.aborted) pick(result)
    } catch (error) {
      if (!controller.signal.aborted) report(error)
    } finally {
      if (pending.current === controller) {
        pending.current = undefined
        setBusy(false)
      }
    }
  }
  return {busy, submit}
}
