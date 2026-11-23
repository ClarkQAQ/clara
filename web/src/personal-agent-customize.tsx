import { useEffect, useId, useRef, useState } from 'react'
import { ImagePlus } from 'lucide-react'
import { DisplayError, checkHttpResponse } from './errors'
import { api, uploadResource } from './api'
import { ClaraAvatar, personalAgentAvatarPresets } from './clara-avatar'
import { Dialog } from './dialog'
import { defaultPersonalAgentName } from './personal-agent-name'
import type { Conversation } from './rpc/clara/v1/conversations_pb'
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
  const [progress, setProgress] = useState<'uploading' | 'saving'>()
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

  function selectFile(file: File) {
    if (file.size > 5 * 1024 * 1024) {
      report(new DisplayError('头像不能超过 5 MB'))
      return
    }
    const path = '/uploads/' + crypto.randomUUID() + '/' + file.name.replaceAll('\\', '_')
    setAvatar({path, upload: {file, previewURL: URL.createObjectURL(file)}})
  }

  function dismiss() {
    if (!saving.current) close()
  }

  async function save() {
    if (saving.current || !name || nameTooLong) return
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

  return <Dialog title={`定制 ${initial.title}`} close={dismiss} closeDisabled={!!progress} hideTitle className="personal-agent-customize">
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
        <input hidden ref={uploader} type="file" accept="image/png,image/jpeg,image/gif,image/webp" disabled={!!progress}
          onChange={event => {
            const file = event.target.files?.[0]
            event.target.value = ''
            if (file) selectFile(file)
          }} />
      </div>
      <footer className="personal-agent-customize-footer">
        <button type="submit" className="primary" ref={saveButton} aria-disabled={!!progress || undefined}
          disabled={!name || nameTooLong}>
          <span aria-live="polite">{progress === 'uploading' ? '正在上传头像…' : progress === 'saving' ? '保存中…' : '保存'}</span>
        </button>
      </footer>
    </form>
  </Dialog>
}
