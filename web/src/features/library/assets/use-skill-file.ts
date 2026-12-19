import { useEffect, useState } from 'react'
import { libraryRequest } from '../../../shared/api/transfers'
import { checkHttpResponse, errorMessage } from '../../../shared/errors/errors'
import { filePreviewKind } from '../../documents/file-preview-types'

export type Member = { path: string; directory: boolean; size: number; origin?: string; blob?: Blob; text?: string }
export type SkillFileAction = { type: 'create' | 'rename' | 'actions'; path: string }
export const manifest = 'SKILL.md'
export const parentOf = (path: string) => path.split('/').slice(0, -1).join('/')
const textName = (path: string) =>
  /(?:^|\/)(?:LICENSE|README|Makefile|Dockerfile)$|\.(?:md|markdown|txt|yaml|yml|json|toml|xml|html?|css|svg|py|go|js|ts|tsx|jsx|sh|sql|csv|ini|cfg|log|env)$/i.test(
    path
  )
export function useSkillFile(nodeId: string, revision: string | undefined, selection: string, selected: Member | undefined, setIssue: (issue: string) => void) {
  const [text, setText] = useState<{ path: string; value: string }>()
  const [binary, setBinary] = useState<{ path: string; url: string; blob: Blob; data?: ArrayBuffer }>()
  const origin = selected?.origin
  const blob = selected?.blob
  useEffect(() => {
    const controller = new AbortController()
    setText(undefined)
    setBinary(undefined)
    let url: string | undefined
    if (selection !== manifest && selected && !selected.directory) {
      void (async () => {
        const data =
          blob ||
          (origin
            ? await checkHttpResponse(
                await libraryRequest('skill/file', { id: nodeId, path: origin }, { signal: controller.signal })
              ).blob()
            : new Blob([''], { type: 'text/plain' }))
        if (controller.signal.aborted) return
        if (textName(selection) || data.type.startsWith('text/') || (!origin && !blob)) {
          const value = new TextDecoder('utf-8', {ignoreBOM:true}).decode(await data.arrayBuffer())
          if (!controller.signal.aborted) setText({ path: selection, value })
        } else {
          const kind = filePreviewKind(data.type)
          const bytes = kind && ['docx', 'xlsx', 'pptx', 'pdf'].includes(kind) ? await data.arrayBuffer() : undefined
          if (controller.signal.aborted) return
          url = URL.createObjectURL(data)
          setBinary({ path: selection, url, blob: data, data: bytes })
        }
      })().catch((e) => {
        if (!controller.signal.aborted) setIssue(errorMessage(e))
      })
    }
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [nodeId, selection, origin, blob, revision, !!selected])
  return {text, binary}
}
