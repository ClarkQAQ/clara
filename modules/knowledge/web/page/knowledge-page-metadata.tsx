import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { beginMetadataEdit, changeMetadataText, editedMetadata, wikiTagsWithInput,
  type DocumentInfo, type DocumentField, type MetadataDraft } from '@clara/documents/web/document-metadata'
import { errorMessage, isNetworkError } from '../../../../web/src/shared/errors/errors'
import { knowledgeApi } from '../knowledge-api'
import { refreshKnowledgeDirectory } from '../knowledge-data'
import type { KnowledgePage } from '../../../../web/src/rpc/cloud/v1/pages_pb'

type EditTarget = {field: DocumentField; trigger: HTMLButtonElement}
type SaveError = {message: string; retry?: boolean; offline?: boolean}

const encoder = new TextEncoder()

function equalTags(left: string[], right: string[]) {
  return left.length === right.length && left.every((tag, index) => tag === right[index])
}

function mergeTags(base:string[], wanted:string[], latest:string[]) {
  return [...latest.filter(tag => !base.includes(tag) || wanted.includes(tag)),
    ...wanted.filter(tag => !base.includes(tag) && !latest.includes(tag))]
}

function fieldChanged(field: DocumentField, first: DocumentInfo, second: DocumentInfo) {
  return field === 'tags' ? !equalTags(first.tags, second.tags) : first[field] !== second[field]
}

function changes(draft: MetadataDraft): DocumentInfo {
  return editedMetadata({...draft,text:draft.text.trim()})
}

export function validateWikiTags(tags: string[]) {
  if (tags.length > 20) return t('knowledge.tagLimit')
  if (tags.some(tag => encoder.encode(tag).length > 120 || /\p{Cc}/u.test(tag))) return t('knowledge.invalidTag')
  return ''
}

function validate(draft: MetadataDraft, value: DocumentInfo, titleLabel: string) {
  if (draft.field === 'tags') return validateWikiTags(value.tags)
  if (draft.field === 'frontmatterJson') {
    try {
      const fields = JSON.parse(value.frontmatterJson || 'null')
      if (fields && typeof fields === 'object' && !Array.isArray(fields)) {
        const key = Object.keys(fields).find(name => ['title','type','description','tags','name'].includes(name))
        return key ? t('knowledge.reserved', { key }) : ''
      }
    } catch {}
    return t('knowledge.invalidJson')
  }
  if (draft.field === 'title') {
    if (!value.title) return t('knowledge.required', { label: titleLabel })
    if (encoder.encode(value.title).length > 600 || /\p{Cc}/u.test(value.title)) return t('knowledge.invalidTitle', { label: titleLabel })
  } else if (encoder.encode(value.description).length > 4000 || value.description.includes('\0')) {
    return t('knowledge.invalidDescription')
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
    page, writable, update, accessError, titleLabel:t('documents.title'),
    persist:(snapshot, value, signal) => knowledgeApi.updatePage({
      pageId:snapshot.id, sessionId:snapshot.sessionId, ...value, baseMetadataRevision:snapshot.metadataRevision,
      baseRevision:snapshot === page && revision !== undefined ? revision : snapshot.revision,
    }, {signal}),
    reload:(snapshot, signal) => knowledgeApi.getPage({pageId:snapshot.id}, {signal}),
  })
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

  const resume = useEffectEvent(() => {
    if (error?.offline && !request.current) void save()
  })
  useEffect(() => {
    const reconnected = () => resume()
    window.addEventListener('online',reconnected)
    return () => {
      request.current?.abort()
      window.removeEventListener('online',reconnected)
    }
  }, [])

  useEffect(() => {
    const current = activeDraft.current
    if (!page || busy || current?.field !== 'tags' || equalTags(current.base.tags,page.tags)) return
    writeDraft({...current, base:page, tags:mergeTags(current.base.tags,current.tags,page.tags)})
  }, [page,busy])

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
    void save(false,true)
  }

  function removeTag(tag: string) {
    const current = activeDraft.current
    if (current?.field !== 'tags' || request.current) return
    writeDraft({...current, tags:current.tags.filter(item => item !== tag)})
    void save(false,true)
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

  async function save(acceptConflict = false, keepTags = false) {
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
    function complete(snapshot:DocumentInfo) {
      if (keepTags && input.current === document.activeElement && !queuedTarget.current) open(snapshot,'tags')
      else finish(snapshot)
    }
    const value = changes(submitted)
    if (!fieldChanged(submitted.field, submitted.base, value)) {
      complete(page)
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
        if (submitted.field === 'tags') {
          value.tags = mergeTags(submitted.base.tags,changes(submitted).tags,snapshot.tags)
        }
        if (!fieldChanged(submitted.field, value, snapshot)) {
          complete(snapshot)
          refreshKnowledgeDirectory()
          return
        }
        if (submitted.field !== 'tags' && fieldChanged(submitted.field, submitted.base, snapshot)) {
          setConflict(snapshot)
          stopTransfer()
          return
        }
        const {title, description, tags} = snapshot
        try {
          const updated = await persist(snapshot, {title, description, tags, [submitted.field]:value[submitted.field]}, signal)
          if (signal.aborted) return
          update(updated)
          complete(updated)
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
      const offline = isNetworkError(ConnectError.from(reason).cause)
      setError({get message() { return code === Code.Aborted ? t('knowledge.busy') : errorMessage(reason) || t('knowledge.saveFailed') }, retry:true, offline})
      stopTransfer()
    } finally {
      if (!signal.aborted) setBusy(false)
      request.current = null
    }
  }

  return {draft, input, busy, dirty, error, conflict, start, cancel, change, addTag, removeTag, compose, save}
}

export type MetadataEditor = ReturnType<typeof usePageMetadata>
