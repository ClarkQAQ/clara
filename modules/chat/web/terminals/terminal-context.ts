import { createContext } from 'react'

export const OpenTerminal = createContext<((id?: string) => void) | null>(null)
