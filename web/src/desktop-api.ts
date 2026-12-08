import { apiURL, authorizedRequest } from './api'
import { DisplayError, checkHttpResponse } from './errors'
import type { ModelChoice } from './reasoning'

declare global {
  interface Window { __CLARA_DESKTOP__?: boolean }
}

export const nativeDesktop = typeof window !== 'undefined' && window.__CLARA_DESKTOP__ === true

export type DesktopStatus = {
  instance: string; authenticated: boolean; connecting?: boolean; loginError?: string
  menuBar: boolean; background: boolean; location?: 'cloud' | 'native'
}
declare const desktopWorkspaceID: unique symbol
export type DesktopWorkspaceID = string & {readonly [desktopWorkspaceID]: true}
export type DesktopWorkspace = {id: DesktopWorkspaceID; name: string; path?: string; shared?: boolean}
export type DesktopDevice = {id: string; name: string; online?: boolean}
export type DesktopLocation = {kind: 'cloud'} | {kind: 'native'} | {kind: 'device'; device: DesktopDevice}
export type DesktopImage = {data: string; mediaType: string}
export const cloudLocation: DesktopLocation = {kind: 'cloud'}
export const nativeLocation: DesktopLocation = {kind: 'native'}
export const ungroupedDesktopWorkspace = 'ungrouped' as DesktopWorkspaceID
let desktopInstance = ''

export function setDesktopInstance(instance: string) {
  desktopInstance = instance
}

export function cloudPageURL(path: string) {
  if (nativeDesktop && !desktopInstance) throw new DisplayError('尚未连接 Clara Cloud')
  return new URL(path, nativeDesktop ? desktopInstance : location.origin).href
}

export type DesktopSession = {
  id: string
  title: string
  root?: string
  cwd?: string
  workspace_id?: DesktopWorkspaceID
  selection?: {model: string; effort: string; planEffort?: string}
  planMode?: boolean
}
export type DesktopTool = {id: string; name: string; title: string; detail: string; output: string; error: string; status: string}
export type DesktopTurn = {
  id: string
  prompt: string
  cells: {kind: string; text: string; tool?: DesktopTool; attachments?: {hash: string; filename: string}[]}[]
  status: string
  planning: boolean
}
export type DesktopQuestion = {id: string; header: string; text: string; options?: {label: string; description: string}[]}
export type DesktopActive = {
  id: string; prompt: string; text: string; thought?: string; tools?: DesktopTool[]; questions?: DesktopQuestion[]; error?: string
}
export type DesktopPlan = {id: string; status: string; summary?: string}
export type DesktopHistory = {
  session: DesktopSession; turns: DesktopTurn[]; before: number; active?: DesktopActive; plan?: DesktopPlan; pendingPlan?: DesktopPlan
}

type Calls = {
  workspaces: [{}, {workspaces: DesktopWorkspace[]}]
  sessions: [{workspace_id?: DesktopWorkspaceID; cursor?: string}, {sessions: DesktopSession[]; cursor?: string}]
  create: [{workspace_id: DesktopWorkspaceID; plan?: boolean}, {session: DesktopSession}]
  history: [{session_id: string; before?: number}, DesktopHistory]
  send: [{session_id: string; text: string; model?: string; effort?: string; plan?: boolean; images?: DesktopImage[];
    approve_plan?: string; resume_plan?: string}, {}]
  plan_mode: [{session_id: string; plan: boolean}, {}]
  discard_plan: [{session_id: string; plan_id: string}, {}]
  stop: [{session_id: string}, {}]
  answer: [{session_id: string; answers: Record<string, string>; dismiss?: boolean}, {}]
}

async function readJSON<T>(response: Response, message?: string): Promise<T> {
  checkHttpResponse(response, message ?? '无法完成桌面请求')
  return response.status === 204 ? {} as T : await response.json() as T
}

function options(params: unknown, signal?: AbortSignal): RequestInit {
  return {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(params), signal}
}

export async function nativeRequest<T>(path: string, params: unknown = {}, signal?: AbortSignal) {
  return readJSON<T>(await fetch('/desktop/' + path, options(params, signal)))
}

export async function chooseDesktopFolder() {
  const workspace = await nativeRequest<DesktopWorkspace | null>('folder')
  return workspace?.id ? workspace : null
}

export async function desktopDevices(signal?: AbortSignal) {
  const result = await readJSON<{devices: DesktopDevice[]}>(await authorizedRequest(apiURL('/desktop/devices'), options({}, signal)))
  return result.devices ?? []
}

export async function authorizeDesktop(redirectURI: string, challenge: string) {
  return readJSON<{code: string}>(await authorizedRequest(apiURL('/desktop/authorize'), options({
    redirect_uri: redirectURI, code_challenge: challenge,
  })), '无法授权桌面应用')
}

export function desktopCall<M extends keyof Calls>(location: Exclude<DesktopLocation, {kind: 'cloud'}>,
  method: M, params: Calls[M][0], signal?: AbortSignal, requestId: string = crypto.randomUUID()): Promise<Calls[M][1]> {
  const call = {request_id: requestId, method, params}
  if (location.kind === 'native') return nativeRequest<Calls[M][1]>('call', call, signal)
  return authorizedRequest(apiURL('/desktop/call'), options({...call, device_id: location.device.id}, signal))
    .then(response => readJSON<Calls[M][1]>(response, '无法访问此设备'))
}

export function savedDesktopModel(session?: DesktopSession): ModelChoice | undefined {
  return session?.selection?.model ? {alias: session.selection.model, effort: session.selection.effort} : undefined
}
