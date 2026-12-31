import { t } from '../../../../web/src/shared/i18n'
import type { RoutingOption } from '../../../../web/src/rpc/cloud/v1/models_pb'
import { api } from '../../../../web/src/shared/api/api'
import type { LoadOptions } from '../../../../web/src/shared/ui/dropdown'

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
    case 'all_enabled_keys': return t('admin.model.allKeys')
    case 'no_key_required': return t('admin.model.noKey')
    case 'disabled_channel': return t('admin.model.disabledChannel', {channelName: option.channelName})
    default: return option.label
  }
}
