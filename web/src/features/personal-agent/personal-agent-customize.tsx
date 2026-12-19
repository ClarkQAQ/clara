import { useEffect, useId, useRef, useState } from 'react'
import { ImagePlus } from 'lucide-react'
import { DisplayError, checkHttpResponse } from '../../shared/errors/errors'
import { api } from '../../shared/api/api'
import { uploadResource } from '../../shared/api/transfers'
import { ClaraAvatar, personalAgentAvatarPresets } from './clara-avatar'
import { Dialog } from '../../shared/ui/dialog'
import { imageUploadAccept, prepareImageUpload } from '../library/uploads/image-upload'
import { defaultPersonalAgentName } from './personal-agent-name'
import type { Conversation } from '../../rpc/cloud/v1/conversations_pb'
import './personal-agent-customize.css'

type AvatarDraft = { path: string; upload?: { file: File; previewURL: string } }

export function PersonalAgentCustomize({ conversation, close, report }: {
  conversation: Conversation
  close: () => void
  report: (error: unknown) => void
}) {
  const [initial] = useState(() => ({
    title: conversation.title || defaultPersonalAgentName,
    avatarPath: conversation.avatarPath,
  }))
  const [title, setTitle] = useState(initial.title)
  const [{path: avatarPath, upload}, setAvatar] = useState<AvatarDraft>({path: initial.avatarPath})
  const [uploadedPath, setUploadedPath] = useState('')
  const [progress, setProgress] = useState<'preparing' | 'uploading' | 'saving'>()
  const selection = useRef<AbortController>(undefined)
  const saving = useRef(false)
  const uploader = useRef<HTMLInputElement>(null)
  const saveButton = useRef<HTMLButtonElement>(null)
  const nameErrorId = useId()

  const name = title.trim()
  const titleChanged = title !== initial.title && name !== initial.title
  const nameTooLong = titleChanged && Array.from(name).length > 120

  useEffect(() => {
    if (!upload) return
    return () => URL.revokeObjectURL(upload.previewURL)
  }, [upload])

  useEffect(() => () => selection.current?.abort(), [])

  async function selectFile(source: File) {
    if (selection.current || saving.current) return
    const controller = new AbortController()
    const {signal} = controller
    selection.current = controller
    setProgress('preparing')
    try {
      const file = await prepareImageUpload(source, 'avatar', signal, true)
      signal.throwIfAborted()
      if (file.size > 5 * 1024 * 1024) throw new DisplayError('头像不能超过 5 MB')
      const path = '/uploads/' + crypto.randomUUID() + '/' + file.name.replaceAll('\\', '_')
      setAvatar({path, upload: {file, previewURL: URL.createObjectURL(file)}})
    } catch (error) {
      if (!signal.aborted) report(error)
    } finally {
      selection.current = undefined
      if (!signal.aborted) setProgress(undefined)
    }
  }

  function dismiss() {
    if (saving.current) return
    selection.current?.abort()
    close()
  }

  async function save() {
    if (selection.current || saving.current || !name || nameTooLong) return
    const changes = {
      title: titleChanged ? name : undefined,
      avatarPath: avatarPath === initial.avatarPath ? undefined : avatarPath,
    }
    if (changes.title === undefined && changes.avatarPath === undefined) {
      close()
      return
    }

    saving.current = true
    saveButton.current?.focus({preventScroll: true})
    try {
      if (upload && avatarPath !== uploadedPath) {
        setProgress('uploading')
        const response = await uploadResource({kind: 'file', path: avatarPath}, upload.file, {overwrite: true})
        checkHttpResponse(response, '无法上传头像')
        setUploadedPath(avatarPath)
      }
      setProgress('saving')
      await api.setConversationPresentation({id: conversation.id, ...changes})
      close()
    } catch (error) {
      report(error)
    } finally {
      saving.current = false
      setProgress(undefined)
    }
  }

  return <Dialog title={`定制 ${initial.title}`} close={dismiss} closeDisabled={progress === 'uploading' || progress === 'saving'} hideTitle className="personal-agent-customize">
    <form onSubmit={event => {
      event.preventDefault()
      void save()
    }}>
      <div className="personal-agent-customize-body">
        <div className="personal-agent-customize-preview">
          <ClaraAvatar path={avatarPath} color={conversation.color || undefined} name={name || initial.title} previewURL={upload?.previewURL} />
          <input aria-label="名称" type="text" value={title} onChange={event => setTitle(event.target.value)}
            aria-invalid={nameTooLong || undefined} aria-describedby={nameTooLong ? nameErrorId : undefined}
            required disabled={!!progress} />
          {nameTooLong && <p className="personal-agent-customize-name-error error" id={nameErrorId} role="alert">名称不能超过 120 个字符</p>}
        </div>
        <div className="personal-agent-customize-avatars" role="group" aria-label="头像">
          {personalAgentAvatarPresets.map(({path, label}) => <button type="button" key={path} className="personal-agent-avatar-tile"
            aria-label={label} aria-pressed={avatarPath === path} disabled={!!progress} onClick={() => setAvatar({path})}>
            <ClaraAvatar path={path} decorative />
          </button>)}
          <button type="button" className="personal-agent-avatar-tile upload-avatar-tile" aria-label="上传头像" disabled={!!progress}
            onClick={() => uploader.current?.click()}><ImagePlus aria-hidden="true" /></button>
        </div>
        <input hidden ref={uploader} type="file" accept={imageUploadAccept} disabled={!!progress}
          onChange={event => {
            const file = event.target.files?.[0]
            event.target.value = ''
            if (file) void selectFile(file)
          }} />
      </div>
      <footer className="personal-agent-customize-footer">
        <button type="submit" className="primary" ref={saveButton} aria-disabled={!!progress || undefined}
          disabled={!name || nameTooLong}>
          <span aria-live="polite">{progress === 'preparing' ? '正在处理头像…' : progress === 'uploading' ? '正在上传头像…' : progress === 'saving' ? '保存中…' : '保存'}</span>
        </button>
      </footer>
    </form>
  </Dialog>
}
