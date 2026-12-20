import { SpaceSearch } from './knowledge-directory'
import { KnowledgePageView } from './page/knowledge-page'
import type { KnowledgeRoute, NavigateKnowledge } from './knowledge-route'
import './knowledge-spaces.css'

export function KnowledgeSpaceView({route, navigate, accountId}: {
  route: KnowledgeRoute; navigate: NavigateKnowledge; accountId: string
}) {
  return route.pageId
    ? <KnowledgePageView key={route.pageId} pageId={route.pageId} navigate={navigate} accountId={accountId} />
    : <SpaceSearch navigate={navigate} />
}
