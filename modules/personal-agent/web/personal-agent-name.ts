import { createContext, useContext } from 'react'

export const defaultPersonalAgentName = 'Clara'
export const claraBrandName = __CLARA_BRAND_NAME__

export const PersonalAgentNameContext = createContext(defaultPersonalAgentName)

export function usePersonalAgentName() {
  return useContext(PersonalAgentNameContext)
}
