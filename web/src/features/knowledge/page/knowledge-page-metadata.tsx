import { useEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { beginMetadataEdit, changeMetadataText, editedMetadata, wikiTagsWithInput,
  type DocumentInfo, type DocumentField, type MetadataDraft } from '../../documents/document-metadata'
import { errorMessage } from '../../../shared/errors/errors'
import { knowledgeApi } from '../knowledge-api'
import { refreshKnowledgeDirectory } from '../knowledge-data'
import type { KnowledgePage, KnowledgeSpace } from '../../../rpc/cloud/v1/knowledge_spaces_pb'

type EditTarget = {field: DocumentField; trigger: HTMLButtonElement}
type SaveError = {message: string; retry?: boolean}

const encoder = new TextEncoder()

function equalTags(left: string[], right: string[]) {
  return left.length === right.length && left.every((tag, index) => tag === right[index])
}

function fieldChanged(field: DocumentField, first: DocumentInfo, second: DocumentInfo) {
  return field === 'tags' ? !equalTags(first.tags, second.tags) : first[field] !== second[field]
}

function changes(draft: MetadataDraft): DocumentInfo {
  return editedMetadata({...draft,text:draft.text.trim()})
}

export function validateWikiTags(tags: string[]) {
  if (tags.length > 20) return '最多可添加 20 个标签'
  if (tags.some(tag => encoder.encode(tag).length > 120 || /\p{Cc}/u.test(tag))) return '标签过长或包含无效字符'
  return ''
}

function validate(draft: MetadataDraft, value: DocumentInfo, titleLabel: string) {
  if (draft.field === 'tags') return validateWikiTags(value.tags)
  if (draft.field === 'title') {
    if (!value.title) return '请输入' + titleLabel
    if (encoder.encode(value.title).length > 600 || /\p{Cc}/u.test(value.title)) return titleLabel + '过长或包含无效字符'
  } else if (encoder.encode(value.description).length > 4000 || value.description.includes('\0')) {
    return '描述过长或包含无效字符'
  }
  return ''
}

export function usePageMetadata({page, writable, revision, update, accessError}: {
  page?: KnowledgePage
  writable: boolean
  revision?: bigint
  update: (page: KnowledgePage) => void
  accessError: (reason: unknown) => void
}) {
  return useDocumentMetadata({
    page, writable, update, accessError, titleLabel:'页面标题',
    persist:(snapshot, value, signal) => knowledgeApi.updatePage({
      spaceId:snapshot.spaceId, pageId:snapshot.id, ...value, baseMetadataRevision:snapshot.metadataRevision,
      baseRevision:snapshot === page && revision !== undefined ? revision : snapshot.revision,
    }, {signal}),
    reload:(snapshot, signal) => knowledgeApi.getPage({spaceId:snapshot.spaceId, pageId:snapshot.id}, {signal}),
  })
}

function spaceDocument(space: KnowledgeSpace) {
  return {space, title:space.name, description:space.description, tags:[] as string[]}
}

export function useSpaceMetadata(space: KnowledgeSpace, update: (space: KnowledgeSpace) => void) {
  const page = spaceDocument(space)
  const editor = useDocumentMetadata({
    page, writable:space.role === 'owner', titleLabel:'空间名称',
    update:next => update(next.space),
    persist:async ({space}, {title, description}, signal) => spaceDocument(await knowledgeApi.updateSpace({
      spaceId:space.id, name:title, description, baseMetadataRevision:space.metadataRevision,
    }, {signal})),
    reload:async ({space}, signal) => spaceDocument(await knowledgeApi.getSpace({spaceId:space.id}, {signal})),
  })
  return {value:page, editor}
}

function useDocumentMetadata<T extends DocumentInfo>({page, writable, titleLabel, update, accessError, persist, reload}: {
  page?: T
  writable: boolean
  titleLabel: string
  update: (snapshot: T) => void
  accessError?: (reason: unknown) => void
  persist: (snapshot: T, value: DocumentInfo, signal: AbortSignal) => Promise<T>
  reload: (snapshot: T, signal: AbortSignal) => Promise<T>
}) {
  const [draft, setDraft] = useState<MetadataDraft>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<SaveError>()
  const [conflict, setConflict] = useState<DocumentInfo>()
  const request = useRef<AbortController>(null)
  const activeDraft = useRef<MetadataDraft>(undefined)
  const input = useRef<HTMLInputElement | HTMLTextAreaElement>(null)
  const queuedTarget = useRef<EditTarget>(null)
  const composing = useRef(false)
  const commitAfterComposition = useRef(false)
  const dirty = !!draft && fieldChanged(draft.field, draft.base, changes(draft))

  useEffect(() => () => request.current?.abort(), [])

  function writeDraft(next?: MetadataDraft) {
    activeDraft.current = next
    setDraft(next)
  }

  function open(snapshot: DocumentInfo, field: DocumentField) {
    writeDraft(beginMetadataEdit(snapshot, field))
    setError(undefined)
    setConflict(undefined)
  }

  function start(field: DocumentField, trigger: HTMLButtonElement) {
    if (!writable || !page) return
    const current = activeDraft.current
    if (!current) open(page, field)
    else if (current.field !== field) {
      queuedTarget.current = {field, trigger}
      if (!request.current) void save()
    }
  }

  function finish(snapshot: DocumentInfo) {
    const next = queuedTarget.current
    queuedTarget.current = null
    commitAfterComposition.current = false
    composing.current = false
    if (next && next.trigger === document.activeElement) {
      open(snapshot, next.field)
      return
    }
    writeDraft(undefined)
    setError(undefined)
    setConflict(undefined)
  }

  function cancel() {
    if (request.current || !page) return
    queuedTarget.current = null
    finish(page)
  }

  function change(text: string) {
    const current = activeDraft.current
    if (!current || request.current) return
    writeDraft(changeMetadataText(current,text))
    setError(undefined)
  }

  function addTag() {
    const current = activeDraft.current
    if (current?.field !== 'tags' || !current.text.trim() || request.current) return
    const tags = wikiTagsWithInput(current.tags, current.text)
    const validation = validateWikiTags(tags)
    if (validation) {
      setError({message:validation})
      return
    }
    writeDraft({...current, tags, text:''})
    setError(undefined)
  }

  function removeTag(tag: string) {
    const current = activeDraft.current
    if (current?.field !== 'tags' || request.current) return
    writeDraft({...current, tags:current.tags.filter(item => item !== tag)})
    setError(undefined)
  }

  function compose(active: boolean, text?: string) {
    composing.current = active
    if (active) return
    if (text !== undefined) change(text)
    if (commitAfterComposition.current) {
      commitAfterComposition.current = false
      void save()
    }
  }

  function stopTransfer() {
    if (!queuedTarget.current) return
    queuedTarget.current = null
    input.current?.focus({preventScroll:true})
  }

  async function save(acceptConflict = false) {
    const current = activeDraft.current
    if (!current || !page || !writable || request.current) return
    if (composing.current) {
      commitAfterComposition.current = true
      return
    }
    if (conflict && !acceptConflict) {
      stopTransfer()
      return
    }
    const submitted = acceptConflict && conflict ? {...current, base:conflict} : current
    if (submitted !== current) {
      writeDraft(submitted)
      setConflict(undefined)
    }
    const value = changes(submitted)
    if (!fieldChanged(submitted.field, submitted.base, value)) {
      finish(page)
      return
    }
    const validation = validate(submitted, value, titleLabel)
    if (validation) {
      setError({message:validation})
      stopTransfer()
      return
    }
    const controller = new AbortController()
    const {signal} = controller
    request.current = controller
    setBusy(true)
    setError(undefined)
    let snapshot = page
    try {
      for (let attempt = 0; attempt < 2; attempt++) {
        if (!fieldChanged(submitted.field, value, snapshot)) {
          finish(snapshot)
          refreshKnowledgeDirectory()
          return
        }
        if (fieldChanged(submitted.field, submitted.base, snapshot)) {
          setConflict(snapshot)
          stopTransfer()
          return
        }
        const {title, description, tags} = snapshot
        try {
          const updated = await persist(snapshot, {title, description, tags, [submitted.field]:value[submitted.field]}, signal)
          if (signal.aborted) return
          update(updated)
          finish(updated)
          refreshKnowledgeDirectory()
          return
        } catch (reason) {
          if (signal.aborted) return
          if (attempt > 0 || ConnectError.from(reason).code !== Code.Aborted) throw reason
          snapshot = await reload(snapshot, signal)
          if (signal.aborted) return
          update(snapshot)
        }
      }
    } catch (reason) {
      if (signal.aborted) return
      const code = ConnectError.from(reason).code
      if ([Code.NotFound, Code.PermissionDenied, Code.Unauthenticated].includes(code)) accessError?.(reason)
      setError({message:code === Code.Aborted ? '内容仍在更新，请再次保存' : errorMessage(reason) || '保存失败，请重试', retry:true})
      stopTransfer()
    } finally {
      if (!signal.aborted) setBusy(false)
      request.current = null
    }
  }

  return {draft, input, busy, dirty, error, conflict, start, cancel, change, addTag, removeTag, compose, save}
}

export type MetadataEditor = ReturnType<typeof usePageMetadata>
