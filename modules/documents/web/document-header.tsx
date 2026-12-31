import { t } from '../../../web/src/shared/i18n'
import { useLayoutEffect, useRef, useState, type ComponentPropsWithRef, type KeyboardEvent, type Ref } from 'react'
import { beginMetadataEdit, changeMetadataText, editedMetadata,
  type DocumentField, type DocumentInfo, type MetadataDraft } from './document-metadata'
import type { KnowledgePagePresence } from '../../../web/src/rpc/cloud/v1/pages_pb'
import { textCursor, type TextCursor } from './editor/text-cursor'
import { PresenceText } from './editor/presence-text'
import type { MetadataEditor } from '@clara/knowledge/web/page/knowledge-page-metadata'
import { CloseIcon } from '../../../web/src/shared/ui/openai-icons'
import './document-header.css'

const labels = {get title() { return t('documents.title') },get description() { return t('documents.description') },get tags() { return t('documents.tags') },get frontmatterJson() { return t('documents.metadata') }}

export function WikiTagInput({tags, removeTag, tagListLabel = t('documents.pendingTags'), ...input}: ComponentPropsWithRef<'input'> & {
  tags: string[]; removeTag: (tag: string) => void; tagListLabel?: string
}) {
  return <div className="wiki-metadata-tags">
    {!!tags.length && <ul className="wiki-tags" aria-label={tagListLabel}>{tags.map((tag, index) => <li key={index + ':' + tag}>
      <span>{tag}</span><button type="button" className="wiki-tag-remove" aria-label={t('documents.removeTag', { tag })}
        onMouseDown={event => event.preventDefault()} disabled={input.disabled || input.readOnly} onClick={() => removeTag(tag)}><CloseIcon /></button>
    </li>)}</ul>}
    <div className="wiki-tag-entry"><input autoComplete="off" {...input} /></div>
  </div>
}

export function DocumentHeader({value, editor, onChange, readOnly, disabled, titleInput, titleLabel = t('documents.title'),
  canRename = true, viewers = [], presence, descriptionLabel = t('documents.description'), tagLabel = t('documents.tags'), showTags = true, tagError}: {
  value: DocumentInfo
  editor?: MetadataEditor
  viewers?: KnowledgePagePresence[]
  presence?: (cursor?: TextCursor) => void
  canRename?: boolean
  onChange?: (next: DocumentInfo) => void
  readOnly?: boolean
  disabled?: boolean
  titleInput?: Ref<HTMLTextAreaElement>
  titleLabel?: string
  descriptionLabel?: string
  tagLabel?: string
  showTags?: boolean
  tagError?: string
}) {
  const [local, setLocal] = useState(() => titleInput ? beginMetadataEdit(value,'title') : undefined)
  const draft = readOnly ? undefined : editor ? editor.draft : local
  const field = draft?.field
  const {busy, error, conflict} = editor ?? {}
  const header = useRef<HTMLDivElement>(null)
  const composing = useRef(false)
  const tagIndex = useRef(0)
  const restore = useRef<DocumentField>(undefined)
  const input = editor?.input

  useLayoutEffect(() => {
    const target = header.current?.querySelector<HTMLInputElement | HTMLTextAreaElement>('input, textarea')
    if (input) input.current = target ?? null
    if (target) {
      target.focus({preventScroll:true})
      target.setSelectionRange(target.value.length, target.value.length)
    } else if (restore.current) {
      const buttons = header.current?.querySelectorAll<HTMLButtonElement>('button[data-edit="' + restore.current + '"]')
      const trigger = buttons?.[tagIndex.current] ?? buttons?.[0]
      trigger?.focus({preventScroll:true})
    }
    restore.current = undefined
  }, [field, input])

  function start(name: DocumentField, trigger: HTMLButtonElement, index = 0) {
    tagIndex.current = index
    trigger.focus({preventScroll:true})
    if (editor) editor.start(name,trigger)
    else setLocal(beginMetadataEdit(value,name))
  }

  function updateLocal(next: MetadataDraft) {
    setLocal(next)
    onChange?.(editedMetadata(next))
  }

  function removeTag(tag: string) {
    header.current?.querySelector('input')?.focus({preventScroll:true})
    if (editor) editor.removeTag(tag)
    else if (local) updateLocal({...local,tags:local.tags.filter(item => item !== tag)})
  }

  function cancel() {
    restore.current = field
    presence?.()
    if (editor) editor.cancel()
    else if (local) {
      onChange?.({...value,[local.field]:local.base[local.field]})
      setLocal(undefined)
    }
  }

  function confirm(restoreFocus: boolean) {
    presence?.()
    restore.current = restoreFocus ? field : undefined
    if (editor) void editor.save()
    else setLocal(undefined)
  }

  function keyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.nativeEvent.isComposing || event.key === 'Process' || event.keyCode === 229 || composing.current || busy || disabled) return
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      cancel()
      return
    }
    if (event.key !== 'Enter' || event.target instanceof HTMLButtonElement) return
    if (field === 'tags') {
      event.preventDefault()
      if (editor) editor.addTag()
      else if (local && !tagError) setLocal({...local,tags:value.tags,text:''})
    } else if (field === 'title' || event.metaKey || event.ctrlKey) {
      event.preventDefault()
      confirm(true)
    }
  }

  function reportCursor(input:HTMLInputElement | HTMLTextAreaElement) {
    if (field) presence?.(textCursor(field === 'frontmatterJson' ? 'frontmatter' : field,input))
  }

  function drafts(name:string) {
    return viewers.filter(person => person.field === name && person.draft !== undefined && (name !== 'tags' || person.draft)).map(person =>
      <div className="wiki-field-draft" key={person.clientId}><PresenceText text={person.draft ?? ''} cursors={[person]} /></div>)
  }

  function editField() {
    if (!draft) return null
    const {field,text,tags} = draft
    const bindings = {
      value:text, disabled, readOnly:!!busy,
      onFocus:(event: React.FocusEvent<HTMLInputElement | HTMLTextAreaElement>) => reportCursor(event.currentTarget),
      onSelect:(event: React.SyntheticEvent<HTMLInputElement | HTMLTextAreaElement>) => reportCursor(event.currentTarget),
      onBlur:() => presence?.(),
      onChange:(event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
        reportCursor(event.currentTarget)
        if (editor) editor.change(event.target.value)
        else updateLocal(changeMetadataText(draft,event.target.value))
      },
      onCompositionStart:() => {
        composing.current = true
        editor?.compose(true)
      },
      onCompositionEnd:(event: React.CompositionEvent<HTMLInputElement | HTMLTextAreaElement>) => {
        composing.current = false
        editor?.compose(false,event.currentTarget.value)
      },
    }
    return <div className="wiki-metadata-form" data-field={field} onKeyDown={keyDown} onBlur={event => {
      const group = event.currentTarget
      if (event.relatedTarget instanceof Node && group.contains(event.relatedTarget)) return
      // A dialog can restore focus to this field in the same turn.
      queueMicrotask(() => {
        if (group.isConnected && !group.contains(document.activeElement)) confirm(false)
      })
    }}>
      {field === 'title' && <textarea {...bindings} ref={titleInput} rows={1} aria-label={titleLabel} placeholder={titleLabel} />}
      {field === 'frontmatterJson' && <textarea {...bindings} className="wiki-metadata-value wiki-extra-json" rows={3}
        aria-label={t('documents.properties')} spellCheck={false} />}
      {field === 'description' && <textarea {...bindings} className="wiki-metadata-value" rows={1}
        aria-label={descriptionLabel} placeholder={t('documents.addDescription')} />}
      {field === 'tags' && <WikiTagInput {...bindings} tags={tags} aria-label={tagLabel} aria-invalid={!!tagError}
        tagListLabel={t('documents.tags')} placeholder={t('documents.addTag')} removeTag={removeTag} />}
      {error && <div className="wiki-metadata-status">
        <p className="wiki-metadata-error" role="alert">{error.message}</p>
        {error.retry && <button type="button" className="chip" disabled={busy} onClick={() => void editor?.save()}>{t('common.retry')}</button>}
      </div>}
      {conflict && <div className="wiki-metadata-status wiki-metadata-conflict">
        <p role="alert">{t('documents.changed', { field: labels[field], value: (field === 'tags' ? conflict.tags.join(t('shared.listSeparator')) : conflict[field]) || t('documents.empty') })}</p>
        <div className="wiki-metadata-conflict-actions">
          <button type="button" className="chip" onClick={cancel}>{t('documents.useCurrent')}</button>
          <button type="button" className="chip" onClick={() => void editor?.save(true)}>{t('documents.useMine')}</button>
        </div>
      </div>}
    </div>
  }

  function displayDescription() {
    if (readOnly) return value.description && <div className="wiki-metadata-value">{value.description}</div>
    const className = value.description ? 'wiki-metadata-value' : 'wiki-metadata-value wiki-metadata-placeholder'
    return <button type="button" data-edit="description" className={className} disabled={disabled} title={t('common.editField', { field: descriptionLabel })}
      onClick={event => start('description',event.currentTarget)}>{value.description || t('documents.addDescription')}</button>
  }

  function displayTags() {
    if (!value.tags.length) return !readOnly && <button type="button" data-edit="tags"
      className="wiki-metadata-value wiki-metadata-placeholder" disabled={disabled}
      onClick={event => start('tags',event.currentTarget)}>{t('documents.addTag')}</button>
    return <div className="wiki-metadata-tags">
      <ul className="wiki-tags" aria-label={t('documents.tags')}>{value.tags.map((tag,index) => <li key={index + ':' + tag}>
        {readOnly ? <span>{tag}</span> :
          <button type="button" data-edit="tags" className="wiki-tag-trigger" disabled={disabled} aria-label={t('documents.editTag', { tag })}
            onClick={event => start('tags',event.currentTarget,index)}>{tag}</button>}
      </li>)}</ul>
    </div>
  }

  return <div className="wiki-page-header" ref={header}>
    {field === 'title' ? editField() : <h1>{readOnly || !canRename ? value.title :
      <button type="button" data-edit="title" className="wiki-metadata-title" disabled={disabled} title={t('common.editField', { field: titleLabel })}
        onClick={event => start('title',event.currentTarget)}>{value.title || titleLabel}</button>}
    </h1>}
    {drafts('title')}
    <div className="wiki-page-metadata">
      {field === 'description' ? editField() : displayDescription()}
      {drafts('description')}
      {showTags && (field === 'tags' ? editField() : displayTags())}
      {drafts('tags')}
      {editor && (field === 'frontmatterJson' ? editField() : readOnly
        ? value.frontmatterJson && value.frontmatterJson !== '{}' && <code className="wiki-extra-json">{value.frontmatterJson}</code>
        : <button type="button" data-edit="frontmatterJson" className="wiki-metadata-value wiki-extra-json" disabled={disabled}
          aria-label={t('documents.editProperties')} onClick={event => start('frontmatterJson',event.currentTarget)}>
          {value.frontmatterJson && value.frontmatterJson !== '{}' ? value.frontmatterJson : t('documents.metadata')}
        </button>)}
      {drafts('frontmatter')}
      {tagError && <p role="alert" className="wiki-metadata-error">{tagError}</p>}
    </div>
  </div>
}
