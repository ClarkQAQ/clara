import { createClient } from '@connectrpc/connect'
import { rpcTransport } from './api'
import { cloudPageURL } from './desktop-api'
import { SharingService } from './rpc/cloud/v1/sharing_pb'
import { shareInvitePath } from './share-route'

export const sharingApi = createClient(SharingService, rpcTransport)

export function shareInviteURL(token: string) {
  return cloudPageURL(shareInvitePath(token))
}
