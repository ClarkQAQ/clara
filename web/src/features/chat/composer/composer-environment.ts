import React from 'react'

export const ComposerEnvironment = React.createContext<{mobile: boolean; visible: boolean; asr: boolean; temporary: boolean; conversationId?: string}>({
  mobile: false, visible: false, asr: false, temporary: false,
})
