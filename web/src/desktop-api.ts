import { apiURL, authorizedRequest } from './api'
import { checkHttpResponse } from './errors'
import { runtimeMode, type ModelChoice } from './reasoning'

declare const desktopWorkspaceID: unique symbol
export type DesktopWorkspaceID = string & {readonly [desktopWorkspaceID]: true}
export type DesktopWorkspace = {id: DesktopWorkspaceID; name: string}
export type DesktopDevice = {id: string; name: string; online?: boolean}
export type DesktopLocation = {kind: 'cloud'} | {kind: 'device'; device: DesktopDevice}
export type DesktopImage = {data: string; mediaType: string; filename?: string}
export type DesktopAttachment = {hash: string; filename: string; mediaType: string; width: number; height: number; size: number}
export type DesktopImageChunk = {data: string; mediaType: string; next: number}
export const cloudLocation: DesktopLocation = {kind: 'cloud'}

export type DesktopSession = {
  id: string
  title: string
  root?: string
  cwd?: string
  workspace_id?: DesktopWorkspaceID
  selection?: {model: string; effort: string; planEffort?: string; runtimeMode?: string}
  planMode?: boolean
}
export type DesktopTool = {id: string; name: string; title: string; detail: string; output: string; error: string; status: string}
export type DesktopTurn = {
  id: string
  prompt: string
  attachments?: DesktopAttachment[]
  cells: {kind: string; text: string; tool?: DesktopTool; attachments?: DesktopAttachment[]}[]
  status: string
  planning: boolean
}
export type DesktopQuestion = {id: string; header: string; text: string; options?: {label: string; description: string}[]}
export type DesktopActive = {
  runtimeMode?: string
  startedAt?: number
  activity?: DesktopTurn['cells']
  images?: {turnId: string; attachments: DesktopAttachment[]}
  streaming?: boolean
  id: string; prompt: string; text: string; thought?: string; tools?: DesktopTool[]; questions?: DesktopQuestion[]; error?: string
}
export type DesktopPlan = {id: string; status: string; summary?: string}
export type DesktopHistory = {
  attachmentRead?: boolean
  session: DesktopSession; turns: DesktopTurn[]; before: number; active?: DesktopActive; plan?: DesktopPlan; pendingPlan?: DesktopPlan
}

type Calls = {
  workspaces: [{}, {workspaces: DesktopWorkspace[]}]
  sessions: [{workspace_id?: DesktopWorkspaceID; cursor?: string}, {sessions: DesktopSession[]; cursor?: string}]
  create: [{workspace_id: DesktopWorkspaceID; plan?: boolean}, {session: DesktopSession}]
  task_history: [{session_id: string; task_id: string; task_before?: string; task_after?: string}, {events: {sequence: string; text: string}[]; more: boolean}]
  history: [{session_id: string; before?: number}, DesktopHistory]
  attachment_read: [{session_id: string; turn_id: string; hash: string; offset: number; thumbnail: boolean}, DesktopImageChunk]
  send: [{session_id: string; text: string; model?: string; effort?: string; runtime_mode?: string; plan?: boolean; images?: DesktopImage[];
    approve_plan?: string; resume_plan?: string}, {}]
  plan_mode: [{session_id: string; plan: boolean}, {}]
  discard_plan: [{session_id: string; plan_id: string}, {}]
  stop: [{session_id: string}, {}]
  answer: [{session_id: string; answers: Record<string, string>; dismiss?: boolean}, {}]
}

async function readJSON<T>(response: Response, message?: string): Promise<T> {
  checkHttpResponse(response, message ?? '无法完成设备请求')
  return response.status === 204 ? {} as T : await response.json() as T
}

function options(params: unknown, signal?: AbortSignal): RequestInit {
  return {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(params), signal}
}

export async function desktopDevices(signal?: AbortSignal) {
  const result = await readJSON<{devices: DesktopDevice[]}>(await authorizedRequest(apiURL('/desktop/devices'), options({}, signal)))
  return result.devices ?? []
}

export async function authorizeDesktop(redirectURI: string, challenge: string) {
  return readJSON<{code: string}>(await authorizedRequest(apiURL('/desktop/authorize'), options({
    redirect_uri: redirectURI, code_challenge: challenge,
  })), '无法授权设备')
}

export function desktopCall<M extends keyof Calls>(deviceId: string,
  method: M, params: Calls[M][0], signal?: AbortSignal, requestId: string = crypto.randomUUID()): Promise<Calls[M][1]> {
  const call = {device_id: deviceId, request_id: requestId, method, params}
  return authorizedRequest(apiURL('/desktop/call'), options(call, signal))
    .then(response => readJSON<Calls[M][1]>(response, '无法访问此设备'))
}

export function savedDesktopModel(session?: DesktopSession): ModelChoice | undefined {
  return session?.selection?.model ? {alias: session.selection.model, effort: session.selection.effort, runtimeMode: runtimeMode(session.selection.runtimeMode)} : undefined
}
