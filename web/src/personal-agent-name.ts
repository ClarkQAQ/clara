import { createContext, useContext } from 'react'

export const defaultPersonalAgentName = 'Clara'
export const claraBrandName = 'Clara'
export const conversationAgentName = '对话 Agent'

export const PersonalAgentNameContext = createContext(defaultPersonalAgentName)

export function usePersonalAgentName() {
  return useContext(PersonalAgentNameContext)
}
