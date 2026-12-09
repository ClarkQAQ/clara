import { createContext, useContext } from 'react'

export const defaultPersonalAgentName = 'Clara'
export const claraBrandName = 'Clara'

export const PersonalAgentNameContext = createContext(defaultPersonalAgentName)

export function usePersonalAgentName() {
  return useContext(PersonalAgentNameContext)
}
