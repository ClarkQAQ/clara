import { createClient } from '@connectrpc/connect'
import { rpcTransport } from '../../shared/api/api'
import { PagesService } from '../../rpc/cloud/v1/pages_pb'

export const knowledgeApi = createClient(PagesService, rpcTransport)

export type PageKey = {pageId: string}
export type KnowledgeSelection = {pageId: string; title: string; description?: string}
