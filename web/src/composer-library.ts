import { useEffect, useRef, useState } from 'react'
import { api } from './api'
import { skillPart, type InlineReferencePart } from './composer-content'
import { useErrorReporter } from './error-provider'
import { DisplayError } from './errors'
import type { ComposerAttachment } from './home-composer-draft'
import { knowledgeApi } from './knowledge-api'
import { isPackKind } from './library-api'
import { libraryAttachment, libraryJSON, libraryNodeTitle, librarySearchDescription, projectAttachment, type LibraryNode } from './library-nodes'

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

async function resolveSkills(nodes: LibraryNode[], signal: AbortSignal) {
  const ids = new Set(nodes.filter(node => node.kind === 'skill').map(node => node.id))
  const skills = new Map<string, InlineReferencePart>()
  if (!ids.size) return skills
  for await (const batch of api.listSkills({}, {signal})) {
    for (const skill of batch.skills) {
      if (ids.delete(skill.entryId)) skills.set(skill.entryId, skillPart(skill))
    }
    if (!ids.size) break
  }
  return skills
}

async function resolveSelection(nodes: LibraryNode[], signal: AbortSignal): Promise<ComposerLibrarySelection> {
  const skills = await resolveSkills(nodes, signal)
  const parts = await Promise.all(nodes.filter(isChatReference).map(async (node): Promise<InlineReferencePart> => {
    if (node.kind === 'skill') {
      const skill = skills.get(node.id)
      if (!skill) throw new DisplayError('无法引用技能「' + libraryNodeTitle(node) + '」')
      return skill
    }
    const spaceId = node.spaceId!
    const pageId = node.pageId ?? ''
    const {description} = pageId
      ? await knowledgeApi.getPage({spaceId, pageId}, {signal})
      : await knowledgeApi.getSpace({spaceId}, {signal})
    return {case: 'wiki', value: {spaceId, pageId, title: libraryNodeTitle(node), description}}
  }))
  return {parts, attachments: nodes.filter(node => !isChatReference(node)).map(libraryAttachment)}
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
