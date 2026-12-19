import { knowledgeApi } from './knowledge-api'
import { refreshKnowledgeDirectory } from './knowledge-data'
import { StackIcon } from '../../shared/ui/openai-icons'
import type { KnowledgeSpace } from '../../rpc/cloud/v1/knowledge_spaces_pb'
import { ResourceMembersDialog } from '../sharing/storage-members'

export function MembersDialog({space, close}: {space: Pick<KnowledgeSpace,'id'|'name'|'role'>; close: () => void}) {
  const key = {spaceId:space.id}
  return <ResourceMembersDialog target={key} name={space.name} label="资料空间" icon={StackIcon} owner={space.role === 'owner'}
    close={close} changed={refreshKnowledgeDirectory}
    list={signal => knowledgeApi.listMembers(key,{signal})}
    update={(accountId,role) => knowledgeApi.updateMember({...key,accountId,role})}
    remove={accountId => knowledgeApi.removeMember({...key,accountId})} />
}
