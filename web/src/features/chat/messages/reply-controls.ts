import { createContext } from 'react'

export type DraftActions = {append: (text: string) => void}
export const ReplyControls = createContext<{
  draft: DraftActions | null
  expanded?: string
  expand: (id?: string) => void
} | undefined>(undefined)
