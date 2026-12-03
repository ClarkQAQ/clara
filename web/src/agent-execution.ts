import type { ContextOperation, Turn } from './rpc/cloud/v1/conversations_pb'

export function isActiveTurn(turn: Pick<Turn, 'state'>) {
  return turn.state === 'queued' || turn.state === 'running' || turn.state === 'stopping'
}

export function isActiveContextOperation(operation: Pick<ContextOperation, 'state'>) {
  return operation.state === 'running' || operation.state === 'stopping'
}
