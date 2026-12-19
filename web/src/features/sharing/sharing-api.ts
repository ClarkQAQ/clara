import { createClient } from '@connectrpc/connect'
import { rpcTransport } from '../../shared/api/api'
import { SharingService } from '../../rpc/cloud/v1/sharing_pb'
import { shareInvitePath } from './share-route'

export const sharingApi = createClient(SharingService, rpcTransport)

export function shareInviteURL(token: string) {
  return new URL(shareInvitePath(token), location.origin).href
}
