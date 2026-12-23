import { useState } from 'react'
import { errorMessage } from './errors'

export function useErrorMessage(initial?: unknown) {
  const [reason, setReason] = useState(initial)
  return [reason ? errorMessage(reason) : '', setReason] as const
}
