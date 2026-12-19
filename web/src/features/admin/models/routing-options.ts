import type { RoutingOption } from '../../../rpc/cloud/v1/models_pb'
import { api } from '../../../shared/api/api'
import type { LoadOptions } from '../../../shared/ui/dropdown'

let rowSequence=0
export const rowID=()=>String(++rowSequence)
export const pageSize=30
export const channelModelLimit = 500
export function routingOptions(kind:string,id='',excluded:string[]=[]):LoadOptions {
  return async (search,offset,signal)=>{
    const result = await api.listRoutingOptions({kind,id,search,offset,limit:pageSize,excluded},{signal})
    return {...result, options:result.options.map(option=>({...option,label:routingOptionLabel(option)}))}
  }
}

function routingOptionLabel(option: RoutingOption) {
  switch (option.labelKind) {
    case 'all_enabled_keys': return '全部启用密钥'
    case 'no_key_required': return '无需密钥'
    case 'disabled_channel': return `${option.channelName}（停用）`
    default: return option.label
  }
}
