-- name: AgentAutomations :many
SELECT id,title,expression,prompt,next_at,enabled FROM automations WHERE account_id=? ORDER BY title,id;

-- name: InsertAgentAutomation :exec
INSERT INTO automations(id,account_id,title,expression,prompt,next_at,enabled) VALUES(?,?,?,?,?,?,?);

-- name: UpdateAgentAutomation :execrows
UPDATE automations SET title=?,expression=?,prompt=?,next_at=?,enabled=? WHERE id=? AND account_id=?;

-- name: DeleteAgentAutomation :execrows
DELETE FROM automations WHERE id=? AND account_id=?;

-- name: DueAgentAutomations :many
SELECT id,account_id,expression,prompt,next_at FROM automations WHERE enabled=1 AND next_at<=? LIMIT 64;

-- name: InsertAgentAutomationRun :exec
INSERT INTO automation_runs(id,automation_id,account_id,prompt,scheduled_at) VALUES(?,?,?,?,?);

-- name: AdvanceAgentAutomation :exec
UPDATE automations SET next_at=? WHERE id=?;

-- name: UndeliveredAgentAutomationRuns :many
SELECT id,account_id,prompt FROM automation_runs WHERE delivered=0 ORDER BY scheduled_at LIMIT 64;

-- name: DeliverAgentAutomationRun :exec
UPDATE automation_runs SET delivered=1 WHERE id=?;

-- name: AgentPlan :one
SELECT body FROM events WHERE conversation_id=? AND kind='plan' ORDER BY sequence DESC LIMIT 1;

-- name: SetAgentPlanMode :exec
UPDATE conversations SET plan_mode=? WHERE id=? AND kind='ordinary';

-- name: InsertAgentBranch :exec
INSERT INTO conversations(id,account_id,title,kind,updated_at,seed,group_id,branch_source_id,branch_source_title,cwd)
VALUES(?,?,?,?,?,?,?,?,?,'local:///mnt/space');

-- name: CopyAgentBranchMessages :exec
INSERT INTO messages(id,conversation_id,turn_id,role,body,reply_to,question_quote,attachments,created_at,plan_proposal,source_agent_id,source_name,channel_id,channel_label)
  SELECT sqlc.arg(branch_id) || ':' || id,sqlc.arg(branch_id),'',role,body,CASE WHEN reply_to='' THEN '' ELSE sqlc.arg(branch_id) || ':' || reply_to END,
  question_quote,attachments,created_at,plan_proposal,source_agent_id,source_name,channel_id,channel_label
  FROM messages WHERE messages.conversation_id=sqlc.arg(source_id) AND (messages.sequence<=sqlc.arg(through) OR sqlc.arg(through)=0)
  AND NOT EXISTS (SELECT 1 FROM submissions p WHERE p.id=messages.id AND p.status<>'delivered') ORDER BY sequence;

-- name: SetAgentBranchBoundary :exec
UPDATE conversations SET branch_after_message_sequence=coalesce(
  (SELECT max(sequence) FROM messages WHERE conversation_id=sqlc.arg(branch_id)), 0
) WHERE id=sqlc.arg(branch_id);

-- name: AgentBranchCheckpoint :one
SELECT m.sequence,t.checkpoint FROM messages m
  LEFT JOIN runs t ON t.id=m.turn_id AND t.conversation_id=m.conversation_id
  WHERE m.conversation_id=sqlc.arg(conversation_id) AND m.id=sqlc.arg(message_id) AND m.role='assistant';

-- name: AgentBranchMessages :many
SELECT m.id, m.role, m.channel_id, m.created_at, m.attachments, m.question_quote,
  CAST(CASE WHEN CAST(sqlc.arg(project_workspace) AS INTEGER) <> 0 AND p.skills <> '[]' THEN p.draft ELSE m.body END AS TEXT) AS body
FROM messages m LEFT JOIN submissions p ON p.id=m.id
WHERE m.conversation_id=sqlc.arg(conversation_id) AND m.sequence<=sqlc.arg(sequence) AND m.role<>'attachment'
  AND (p.id IS NULL OR p.status='delivered') ORDER BY m.sequence;

-- name: InsertAgentDelegationEvent :exec
INSERT INTO resident_events(id,agent_id,run_id,kind,body,created_at)
  VALUES(?,?,'','delegation',?,?) ON CONFLICT(id) DO NOTHING;

-- name: InsertAgentDelegationCallback :exec
INSERT INTO messages(id,conversation_id,turn_id,role,body,callback,created_at)
  VALUES(?,?,'','callback',?,?,?) ON CONFLICT(id) DO NOTHING;

-- name: TouchAgentConversation :exec
UPDATE conversations SET updated_at=? WHERE id=?;

-- name: AgentRunDelegations :many
SELECT d.id,d.source_agent_id,d.target_id,CAST(coalesce(c.title,d.target_title) AS TEXT) AS target_title,d.message_id,
  CAST(coalesce(i.delivered,0) AS INTEGER) AS delivered FROM delegations d LEFT JOIN conversations c ON c.id=d.target_id
  LEFT JOIN turn_inputs i ON i.turn_id=d.turn_id AND i.message_id=d.message_id WHERE d.turn_id=sqlc.arg(turn_id) AND d.status='pending';

-- name: UnlinkAgentDelegationRun :exec
UPDATE delegations SET turn_id='' WHERE id=?;

-- name: DeleteAgentRunInput :exec
DELETE FROM turn_inputs WHERE turn_id=? AND message_id=?;

-- name: RemoveAgentSubmission :exec
UPDATE submissions SET status='removed' WHERE id=?;

-- name: FinishAgentDelegation :execrows
UPDATE delegations SET status=?,result=?,finished_at=? WHERE id=? AND status='pending';

-- name: AgentCancelableDelegations :many
SELECT d.id,d.source_agent_id,d.target_title,d.message_id,d.turn_id FROM delegations d
  JOIN submissions p ON p.id=d.message_id WHERE d.target_id=sqlc.arg(conversation_id) AND d.status='pending' AND p.status='queued' AND (d.message_id=sqlc.arg(message_id) OR sqlc.arg(message_id)='');

-- name: AgentRunAttachments :many
SELECT role,body,attachments FROM messages WHERE turn_id=? AND role IN ('attachment','assistant') ORDER BY sequence;

-- name: AgentDelegationReceipt :one
SELECT d.id,d.message_id,d.turn_id,CAST(CASE WHEN d.status='pending' THEN coalesce(p.status,'queued') ELSE d.status END AS TEXT) AS status
  FROM delegations d LEFT JOIN submissions p ON p.id=d.message_id WHERE d.source_run_id=? AND d.call_id=?;

-- name: AgentGoal :one
SELECT g.id,g.objective,g.state,g.summary,g.turn_budget,g.turns_used,g.token_budget,g.tokens_used
  FROM goals g JOIN conversations c ON c.id=g.conversation_id WHERE c.account_id=? AND c.id=? AND c.kind='ordinary';

-- name: InsertAgentGoal :execrows
INSERT INTO goals(id,conversation_id,objective,state,turn_budget,token_budget) VALUES(?,?,?,'active',?,?)
  ON CONFLICT(conversation_id) DO UPDATE SET id=excluded.id,objective=excluded.objective,state='active',summary='',turn_budget=excluded.turn_budget,
  turns_used=0,token_budget=excluded.token_budget,tokens_used=0,last_turn='' WHERE goals.state NOT IN ('active','paused');

-- name: AgentPendingGoals :many
SELECT g.id,c.account_id,c.id AS conversation_id,g.objective,g.turns_used,g.turn_budget,g.tokens_used,g.token_budget,
  CAST(coalesce(t.state,'') AS TEXT) AS previous_state FROM goals g JOIN conversations c ON c.id=g.conversation_id LEFT JOIN runs t ON t.id=g.last_turn
  WHERE g.state='active' AND c.kind='ordinary' AND c.archived=0 AND c.locked=0 AND c.paused=0 AND NOT EXISTS
  (SELECT 1 FROM runs WHERE conversation_id=c.id AND state IN ('queued','running')) LIMIT 64;

-- name: PauseAgentGoalAtTick :exec
UPDATE goals SET state='paused' WHERE goals.id=? AND goals.state='active'
  AND EXISTS (SELECT 1 FROM conversations c WHERE c.id=goals.conversation_id AND c.locked=0);

-- name: ExhaustAgentGoal :exec
UPDATE goals SET state='budget_exhausted' WHERE goals.id=? AND goals.state='active'
  AND EXISTS (SELECT 1 FROM conversations c WHERE c.id=goals.conversation_id AND c.locked=0);

-- name: UpdateAgentGoalStatus :execrows
UPDATE goals SET state=?,summary=? WHERE conversation_id=? AND state='active';

-- name: ChargeAgentGoal :exec
UPDATE goals SET tokens_used=tokens_used+? WHERE conversation_id=? AND state='active';

-- name: AgentResidentRunAuthorized :one
SELECT 1 FROM resident_runs r JOIN resident_agents a ON a.id=r.conversation_id
  WHERE r.id=sqlc.arg(run_id) AND a.id=sqlc.arg(agent_id) AND a.account_id=sqlc.arg(account_id) AND r.state='running';

-- name: AgentFaceRunAuthorized :one
SELECT 1 FROM runs r JOIN conversations c ON c.id=r.conversation_id
  WHERE r.id=sqlc.arg(run_id) AND c.id=sqlc.arg(conversation_id) AND c.account_id=sqlc.arg(account_id) AND r.state='running';

-- name: AgentHasOlderMessages :one
SELECT CAST(EXISTS(SELECT 1 FROM messages WHERE conversation_id=? AND sequence<?) AS INTEGER) AS has_older;

-- name: AgentLatestOrdinaryRun :one
SELECT id,state,error,CAST(state='interrupted' AND acknowledged=0 AS INTEGER) AS requires_confirmation FROM turns WHERE conversation_id=? ORDER BY started_at DESC,rowid DESC LIMIT 1;

-- name: AgentPendingQuestion :one
SELECT e.sequence,e.body FROM question_waits w JOIN events e ON e.sequence=w.sequence
  JOIN turns t ON t.id=w.turn_id WHERE w.conversation_id=? AND t.state='running'
  AND w.deadline_ms=0 AND w.resolved_at=0 ORDER BY e.sequence LIMIT 1;

-- name: AgentPendingQuestions :many
SELECT e.sequence,e.turn_id,e.kind,e.body FROM question_waits w JOIN events e ON e.sequence=w.sequence
  JOIN turns t ON t.id=w.turn_id WHERE w.conversation_id=? AND w.resolved_at=0
  AND (w.deadline_ms>0 OR t.state='running') ORDER BY e.sequence;

-- name: AgentLatestMessagePlan :one
SELECT id,plan_proposal FROM messages WHERE conversation_id=? ORDER BY sequence DESC LIMIT 1;

-- name: AgentSentMessage :one
SELECT body,channel_id,reply_to,attachments,delivery_state FROM messages WHERE id=?;

-- Used in a conversation transaction with the files database attached.
-- name: AgentAttachmentDigest :one
SELECT digest FROM files WHERE account_id=? AND path=?;

-- name: AgentSendBinding :one
SELECT platform,CAST(platform||' '||char(183)||' '||peer AS TEXT) AS label,credential FROM channel_bindings WHERE id=? AND account_id=? AND enabled=1;

-- name: AgentWebReply :one
SELECT 1 FROM messages WHERE id=? AND conversation_id=? AND channel_id='web';

-- name: InsertAgentSentMessage :exec
INSERT INTO messages(id,conversation_id,turn_id,role,body,reply_to,attachments,created_at,channel_id,channel_label,delivery_state)
  VALUES(sqlc.arg(message_id),sqlc.arg(conversation_id),sqlc.arg(run_id),'assistant',sqlc.arg(body),sqlc.arg(reply_to),sqlc.arg(attachments),sqlc.arg(created_at),sqlc.arg(channel_id),sqlc.arg(channel_label),sqlc.arg(delivery_state));

-- name: InsertAgentOutboxMessage :exec
INSERT INTO channel_outbox(id,turn_id,message_id,binding_id,credential,body,reply_key,files) VALUES(?,?,?,?,?,?,?,?);

-- name: AgentSendBindings :many
SELECT id,CAST(platform||' '||char(183)||' '||peer AS TEXT) AS label,CAST(platform IN ('wechat','wecom') AS INTEGER) AS reply_required,
  CAST(platform='telegram' OR EXISTS(SELECT 1 FROM channel_inputs i WHERE i.binding_id=channel_bindings.id) AS INTEGER) AS can_send,CAST(platform IN ('telegram','wechat') AS INTEGER) AS attachments
  FROM channel_bindings WHERE account_id=? AND enabled=1 ORDER BY platform,id;

-- name: AgentSentMessageStatus :one
SELECT delivery_state FROM messages WHERE id=? AND turn_id=?;

-- name: UpdateAgentPresentation :exec
UPDATE conversations SET title=?,color=?,pinned=?,model_alias=?,reasoning_effort=?,avatar_path=? WHERE id=?;

-- name: PauseAgentConversation :exec
UPDATE conversations SET paused=1 WHERE id=?;

-- name: AgentRunningCheckpoint :one
SELECT id,checkpoint FROM runs WHERE conversation_id=? AND state='running';

-- name: ResumeAgentConversation :exec
UPDATE conversations SET paused=0,queue_paused=0 WHERE id=?;

-- name: AgentUnconfirmedCount :one
SELECT CAST(count(*) AS INTEGER) FROM runs WHERE conversation_id=? AND state='interrupted' AND acknowledged=0;

-- name: AgentQueuedInputCount :one
SELECT CAST((SELECT count(*) FROM submissions WHERE conversation_id=? AND status='queued')+(SELECT count(*) FROM resident_events WHERE agent_id=? AND delivered=0) AS INTEGER) AS pending;

-- name: AgentLatestPlanProposal :one
SELECT m.body FROM messages m JOIN turns t ON t.id=m.turn_id AND t.conversation_id=m.conversation_id
  WHERE m.id=sqlc.arg(message_id) AND m.conversation_id=sqlc.arg(conversation_id) AND m.role='assistant' AND t.state='completed' AND t.plan_mode=1
  AND m.sequence=(SELECT max(sequence) FROM messages WHERE messages.conversation_id=sqlc.arg(conversation_id));

-- name: DisableAgentPlanMode :exec
UPDATE conversations SET plan_mode=0 WHERE id=?;

-- name: UpdateAgentMessageFeedback :execrows
UPDATE messages SET disliked=sqlc.arg(disliked)
  WHERE messages.id=sqlc.arg(message_id) AND messages.conversation_id=sqlc.arg(conversation_id) AND role='assistant' AND EXISTS
  (SELECT 1 FROM conversations WHERE conversations.id=sqlc.arg(conversation_id) AND account_id=sqlc.arg(account_id) AND kind='ordinary');

-- name: AgentQuestionRequest :one
SELECT w.sequence,w.deadline_ms,w.resolved_at,w.answers,e.body FROM question_waits w JOIN events e ON e.sequence=w.sequence
  WHERE w.turn_id=sqlc.arg(turn_id) AND w.call_id=sqlc.arg(call_id);

-- name: AgentRunQuestionWaiting :one
SELECT CAST(EXISTS(SELECT 1 FROM question_waits w WHERE w.turn_id=sqlc.arg(turn_id) AND w.resolved_at=0
  AND w.deadline_ms=0) AS INTEGER);

-- name: AgentRunIsRunning :one
SELECT CAST(state='running' AS INTEGER) AS running FROM runs WHERE id=?;

-- name: InsertAgentQuestionEvent :execlastid
INSERT INTO events(conversation_id,turn_id,kind,body,created_at) VALUES(?,?,?,?,?);

-- name: InsertAgentQuestionWait :exec
INSERT INTO question_waits(turn_id,conversation_id,call_id,sequence,deadline_ms) VALUES(?,?,?,?,?);

-- name: AgentQuestionDelegations :many
SELECT d.id,d.source_agent_id,d.target_title,d.message_id FROM delegations d
  JOIN turn_inputs i ON i.turn_id=d.turn_id AND i.message_id=d.message_id WHERE d.turn_id=? AND d.status='pending' AND i.delivered=1;

-- name: AgentQuestionResolvedAt :one
SELECT resolved_at FROM question_waits WHERE sequence=?;

-- name: ResolveAgentQuestion :exec
UPDATE question_waits SET resolved_at=?,answers=? WHERE sequence=?;

-- name: AgentQueueState :one
SELECT queue_paused,queue_version FROM conversations WHERE id=?;

-- name: AgentQueuedSubmissions :many
SELECT id,role,source_agent_id,source_name,body,reply_to,question_quote,attachments,draft,skills,created_at FROM submissions WHERE conversation_id=? AND status='queued' ORDER BY sequence;

-- name: AgentWithdrawnQuestionQuote :one
SELECT question_quote FROM submissions WHERE conversation_id=? AND id=? AND role='user' AND status='removed' AND question_quote<>'';

-- name: BumpAgentQueue :exec
UPDATE conversations SET queue_version=queue_version+1,updated_at=? WHERE id=?;

-- name: AgentDelegatorName :one
SELECT c.title FROM resident_runs r JOIN conversations c ON c.id=r.conversation_id
  WHERE r.id=sqlc.arg(run_id) AND c.id=sqlc.arg(conversation_id) AND c.account_id=sqlc.arg(account_id) AND r.state='running';

-- name: AgentDispatchByID :one
SELECT d.request_hash,d.message_id,d.turn_id,CAST(CASE WHEN d.status='pending' THEN coalesce(p.status,'queued') ELSE d.status END AS TEXT) AS status
  FROM delegations d LEFT JOIN submissions p ON p.id=d.message_id WHERE d.id=?;

-- name: AgentHasSubmissionOrMessage :one
SELECT CAST(EXISTS(SELECT 1 FROM messages WHERE messages.id=sqlc.arg(message_id)) OR EXISTS(SELECT 1 FROM submissions WHERE submissions.id=sqlc.arg(message_id)) AS INTEGER) AS found;

-- name: AgentExistingSubmission :one
SELECT fingerprint,turn_id,status FROM submissions WHERE id=?;

-- name: AgentUnreadRunInput :one
SELECT CAST(EXISTS(SELECT 1 FROM turn_inputs WHERE message_id=? AND delivered=0) AS INTEGER) AS unread;

-- name: AgentReplyExists :one
SELECT 1 FROM messages WHERE conversation_id=? AND id=?;

-- name: AgentQueuedSubmissionCount :one
SELECT CAST(count(*) AS INTEGER) FROM submissions WHERE conversation_id=? AND status='queued';

-- name: RemoveAgentQueuedSubmissions :exec
UPDATE submissions SET status='removed' WHERE conversation_id=? AND status='queued';

-- name: ResumeAgentQueue :exec
UPDATE conversations SET queue_paused=0 WHERE id=?;

-- name: ClearAgentReasoningEffort :exec
UPDATE conversations SET reasoning_effort='' WHERE id=?;

-- name: SetAgentModel :exec
UPDATE conversations SET model_alias=?,reasoning_effort=? WHERE id=?;

-- name: InsertAgentSubmission :exec
INSERT INTO submissions(id,conversation_id,role,source_agent_id,source_name,body,reply_to,question_quote,attachments,draft,skills,mode,status,fingerprint,model_alias,reasoning_effort,plan_mode,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?);

-- name: InsertAgentDelegation :exec
INSERT INTO delegations(id,source_agent_id,source_run_id,call_id,request_hash,target_id,target_title,message_id,created_at) VALUES(?,?,?,?,?,?,?,?,?);

-- name: AgentActiveRun :one
SELECT id FROM runs WHERE conversation_id=? AND state IN ('queued','running');

-- name: AgentNextSubmission :one
SELECT id FROM submissions WHERE conversation_id=? AND status='queued' ORDER BY (mode='steer') DESC,sequence LIMIT 1;

-- name: RenameAgentConversation :exec
UPDATE conversations SET title=? WHERE id=?;

-- name: AgentSubmissionStatus :one
SELECT turn_id,status FROM submissions WHERE id=?;

-- name: AgentExistingMessage :one
SELECT turn_id,body,reply_to,attachments FROM messages WHERE id=?;

-- name: AgentHasUnconfirmedRunWhenActive :one
SELECT CAST(EXISTS(SELECT 1 FROM runs r JOIN conversations c ON c.id=r.conversation_id WHERE r.conversation_id=? AND r.state='interrupted' AND r.acknowledged=0 AND c.paused=0) AS INTEGER) AS blocked;

-- name: AgentSubmissionForRun :one
SELECT p.role,p.source_agent_id,p.source_name,p.body,p.reply_to,p.question_quote,p.attachments,p.model_alias,p.reasoning_effort,
  CAST(CASE WHEN a.id IS NULL THEN p.plan_mode ELSE 0 END AS INTEGER) AS plan_mode,p.created_at
FROM submissions p LEFT JOIN resident_agents a ON a.id=p.conversation_id
WHERE p.id=? AND p.conversation_id=? AND p.status='queued';

-- name: AgentActiveRunCount :one
SELECT CAST(count(*) AS INTEGER) FROM runs t JOIN conversations c ON c.id=t.conversation_id
  WHERE c.account_id=sqlc.arg(account_id) AND t.state IN ('queued','running') AND NOT EXISTS (
  SELECT 1 FROM question_waits w WHERE w.turn_id=t.id AND w.resolved_at=0 AND w.deadline_ms=0);

-- name: InsertQueuedAgentRun :exec
INSERT INTO runs(id,conversation_id,state,started_at,model_alias,reasoning_effort,plan_mode)
VALUES(sqlc.arg(run_id),sqlc.arg(conversation_id),'queued',sqlc.arg(started_at),sqlc.arg(model_alias),sqlc.arg(reasoning_effort),sqlc.arg(plan_mode));

-- name: InsertAgentSubmissionMessage :exec
INSERT INTO messages(id,conversation_id,turn_id,role,source_agent_id,source_name,body,reply_to,question_quote,attachments,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET turn_id=excluded.turn_id;

-- name: InsertAgentRunInput :exec
INSERT INTO turn_inputs(turn_id,message_id) VALUES(?,?);

-- name: SteerAgentSubmission :exec
UPDATE submissions SET status='steering',turn_id=? WHERE id=?;

-- name: LinkAgentDelegationRun :exec
UPDATE delegations SET turn_id=? WHERE message_id=? AND status='pending';

-- name: ReleaseAgentResidentEvents :exec
UPDATE resident_events SET run_id='' WHERE run_id=? AND delivered=0;

-- name: RequeueAgentRunInputs :exec
INSERT INTO submissions(id,conversation_id,turn_id,role,body,reply_to,question_quote,attachments,draft,mode,status,model_alias,reasoning_effort,plan_mode,created_at)
  SELECT m.id,m.conversation_id,'',m.role,m.body,m.reply_to,m.question_quote,m.attachments,m.body,'steer','queued',t.model_alias,t.reasoning_effort,coalesce(t.plan_mode,0),m.created_at
  FROM turn_inputs i JOIN messages m ON m.id=i.message_id JOIN runs t ON t.id=i.turn_id WHERE i.turn_id=? AND i.delivered=0
  ON CONFLICT(id) DO UPDATE SET status='queued',turn_id='';

-- name: DeleteUnreadAgentRunInputs :exec
DELETE FROM turn_inputs WHERE turn_id=? AND delivered=0;

-- name: AgentsWithQueuedSubmissions :many
SELECT c.id,c.account_id FROM conversations c WHERE c.archived=0 AND c.locked=0 AND c.paused=0 AND c.queue_paused=0
  AND EXISTS(SELECT 1 FROM submissions WHERE conversation_id=c.id AND status='queued')
  AND NOT EXISTS(SELECT 1 FROM runs WHERE conversation_id=c.id AND (state IN ('queued','running') OR (state='interrupted' AND acknowledged=0)))
  AND NOT EXISTS(SELECT 1 FROM context_operations WHERE conversation_id=c.id AND state='running');

-- name: AgentQueuePromotionCandidate :one
SELECT p.id FROM submissions p JOIN conversations c ON c.id=p.conversation_id
  WHERE c.id=sqlc.arg(conversation_id) AND c.archived=0 AND c.locked=0 AND c.paused=0 AND c.queue_paused=0 AND p.status='queued'
  AND NOT EXISTS(SELECT 1 FROM runs WHERE conversation_id=c.id AND state IN ('queued','running'))
  AND NOT EXISTS(SELECT 1 FROM context_operations WHERE conversation_id=c.id AND state='running')
  ORDER BY (p.mode='steer') DESC,p.sequence LIMIT 1;

-- name: AgentQueueOperation :one
SELECT fingerprint,result FROM queue_operations WHERE conversation_id=? AND request_id=?;

-- name: ChangeAgentSubmissionToSteer :exec
UPDATE submissions SET mode='steer' WHERE id=?;

-- name: InsertAgentQueueOperation :exec
INSERT INTO queue_operations(conversation_id,request_id,fingerprint,result) VALUES(?,?,?,?);

-- name: AgentReasoningBytes :one
SELECT CAST(coalesce(sum(length(CAST(body AS BLOB))),0) AS INTEGER) AS used
  FROM events WHERE turn_id=? AND kind IN ('reasoning.summary','reasoning.text');

-- name: ClearAgentReasoningPreview :exec
DELETE FROM events WHERE turn_id=? AND kind='reasoning.preview';

-- name: InsertAgentReasoningPreview :exec
INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
  SELECT conversation_id,id,'reasoning.preview',?,? FROM runs WHERE id=? AND state='running';

-- name: AgentRunnableResidentRuns :many
SELECT t.id AS run_id,a.id AS agent_id,a.account_id,c.title,c.cwd,t.model_alias,t.reasoning_effort,
  CAST(coalesce(retired.reason, '') AS TEXT) AS retired_mode
  FROM resident_runs t JOIN resident_agents a ON a.id=t.conversation_id JOIN conversations c ON c.id=a.id
  LEFT JOIN resident_retired_runs retired ON retired.run_id=t.id
  WHERE (a.paused=0 OR retired.run_id IS NOT NULL) AND t.state IN ('queued','running') AND NOT EXISTS
  (SELECT 1 FROM resident_runs b WHERE b.conversation_id=a.id AND b.state='interrupted' AND b.acknowledged=0)
  ORDER BY t.started_at,t.id;

-- name: AgentResidentLatestInput :one
SELECT m.sequence,m.channel_id,m.id
  FROM resident_events e JOIN messages m ON m.id=e.message_id
  WHERE e.agent_id=? AND e.run_id=? AND e.delivered=1 ORDER BY e.sequence DESC LIMIT 1;

-- name: AgentResidentHasReply :one
SELECT CAST(EXISTS(SELECT 1 FROM messages
  WHERE conversation_id=sqlc.arg(conversation_id) AND sequence>sqlc.arg(after) AND turn_id=sqlc.arg(turn_id) AND role='assistant') AS INTEGER) AS sent;

-- name: AgentResidentEvent :one
SELECT run_id,body FROM resident_events WHERE id=?;

-- name: InsertAgentResidentEvent :exec
INSERT INTO resident_events(id,agent_id,run_id,kind,body,created_at) VALUES(?,?,?,?,?,?);

-- name: AdvanceAgentGoalRun :execrows
UPDATE goals SET last_turn=sqlc.arg(run_id),turns_used=turns_used+1 WHERE id=sqlc.arg(goal_id) AND conversation_id=sqlc.arg(conversation_id) AND state='active' AND turns_used=sqlc.arg(expected_turns);

-- name: AgentActiveResidentRun :one
SELECT id FROM resident_runs WHERE conversation_id=? AND state IN ('queued','running');

-- name: InsertQueuedResidentRun :exec
INSERT INTO resident_runs(id,conversation_id,state,started_at,model_alias,reasoning_effort,plan_mode)
VALUES(sqlc.arg(run_id),sqlc.arg(conversation_id),'queued',sqlc.arg(started_at),sqlc.arg(model_alias),sqlc.arg(reasoning_effort),0);

-- name: AgentsWithPendingResidentEvents :many
SELECT DISTINCT e.agent_id,a.account_id FROM resident_events e JOIN resident_agents a ON a.id=e.agent_id
  JOIN conversations c ON c.id=a.id WHERE e.delivered=0 AND e.run_id=''
  AND (e.message_id='' OR (e.kind='channel' AND NOT EXISTS(SELECT 1 FROM submissions p WHERE p.id=e.message_id)))
  AND e.kind<>'goal' AND a.paused=0 AND c.queue_paused=0
  AND NOT EXISTS(SELECT 1 FROM context_operations WHERE conversation_id=c.id AND state='running');

-- name: AssignAgentResidentEvents :exec
UPDATE resident_events SET run_id=? WHERE agent_id=? AND run_id='' AND delivered=0 AND message_id='' AND kind<>'goal';

-- name: InsertDeferredResidentChannelInput :exec
INSERT INTO resident_events(id,agent_id,run_id,kind,message_id,created_at)
VALUES(sqlc.arg(message_id),sqlc.arg(conversation_id),'','channel',sqlc.arg(message_id),sqlc.arg(created_at));

-- name: SetDeferredResidentChannelTurn :exec
UPDATE messages SET turn_id=sqlc.arg(run_id)
WHERE id IN (SELECT e.message_id FROM resident_events e WHERE e.agent_id=sqlc.arg(conversation_id) AND e.run_id='' AND e.kind='channel' AND e.delivered=0
  AND NOT EXISTS(SELECT 1 FROM submissions p WHERE p.id=e.message_id));

-- name: AssignDeferredResidentChannelInputs :execrows
INSERT INTO turn_inputs(turn_id,message_id)
SELECT sqlc.arg(run_id),e.message_id FROM resident_events e
WHERE e.agent_id=sqlc.arg(conversation_id) AND e.run_id='' AND e.kind='channel' AND e.delivered=0 AND e.message_id<>''
  AND NOT EXISTS(SELECT 1 FROM submissions p WHERE p.id=e.message_id);

-- name: AgentHasDeliveredInput :one
SELECT CAST(EXISTS(SELECT 1 FROM turn_inputs WHERE turn_id=sqlc.arg(run_id) AND delivered=1)
  OR EXISTS(SELECT 1 FROM resident_events WHERE run_id=sqlc.arg(run_id) AND delivered=1 AND kind<>'goal') AS INTEGER) AS delivered;

-- name: AgentPendingRunInputs :many
SELECT m.id,m.role,
  CAST(CASE WHEN CAST(sqlc.arg(project_workspace) AS INTEGER) <> 0 AND p.skills <> '[]' THEN p.draft ELSE m.body END AS TEXT) AS body,
  m.reply_to,CAST(coalesce(r.body,'') AS TEXT) AS quoted_body,m.attachments,m.channel_id,m.sequence,m.created_at,m.question_quote FROM turn_inputs i
  JOIN messages m ON m.id=i.message_id LEFT JOIN messages r ON r.id=m.reply_to LEFT JOIN submissions p ON p.id=m.id
  WHERE i.turn_id=sqlc.arg(run_id) AND i.delivered=0 AND NOT EXISTS(SELECT 1 FROM resident_agents a WHERE a.id=m.conversation_id)
  UNION ALL
  SELECT e.id,e.kind,coalesce(m.body,e.body),coalesce(m.reply_to,''),coalesce(q.body,''),coalesce(m.attachments,'[]'),coalesce(m.channel_id,'internal'),e.sequence,coalesce(m.created_at,e.created_at),coalesce(m.question_quote,'')
  FROM resident_events e LEFT JOIN messages m ON m.id=e.message_id LEFT JOIN messages q ON q.id=m.reply_to
  WHERE e.run_id=sqlc.arg(run_id) AND e.delivered=0 AND e.kind<>'goal' ORDER BY 8 LIMIT 32;

-- name: DeliverAgentResidentEvent :exec
UPDATE resident_events SET delivered=1 WHERE id=? AND run_id=?;

-- name: MarkAgentResidentMessageRead :exec
UPDATE messages SET delivery_state='read'
  WHERE id=(SELECT message_id FROM resident_events WHERE resident_events.id=sqlc.arg(event_id) AND run_id=sqlc.arg(run_id) AND delivered=1)
  AND role IN ('user','channel');

-- name: DeliverAgentRunInput :exec
UPDATE turn_inputs SET delivered=1 WHERE turn_id=? AND message_id=?;

-- name: DeliverAgentSubmission :exec
UPDATE submissions SET status='delivered' WHERE id=?;

-- name: AgentResidentIdentityExists :one
SELECT CAST(EXISTS(SELECT 1 FROM resident_agents WHERE id=?) AS INTEGER) AS resident;

-- name: InsertAgentAnswer :exec
INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at,plan_proposal) VALUES(?,?,?,?,?,?,?);

-- name: FinishAgentRun :exec
UPDATE runs SET state=?,error=?,finished_at=? WHERE id=?;

-- name: ClearResidentRunCheckpoint :exec
UPDATE resident_runs SET checkpoint=NULL WHERE id=?;

-- name: AdvanceAgentStreamFloor :exec
UPDATE conversations SET stream_floor=max(stream_floor,coalesce(
  (SELECT max(sequence) FROM events WHERE turn_id=? AND kind='text.delta'),0)) WHERE id=?;

-- name: ClearAgentRunDeltas :exec
DELETE FROM events WHERE turn_id=? AND kind IN ('text.delta','reasoning.preview');

-- name: PauseAgentQueue :exec
UPDATE conversations SET queue_paused=1 WHERE id=?;

-- name: CancelAgentSynchronousQuestions :many
UPDATE question_waits SET resolved_at=sqlc.arg(resolved_at),answers='' WHERE turn_id=sqlc.arg(turn_id)
  AND deadline_ms=0 AND resolved_at=0 RETURNING sequence;

-- name: InsertAgentConversation :exec
INSERT INTO conversations(id,account_id,title,kind,updated_at,group_id,temporary,avatar_path,cwd)
  VALUES(?,?,?,?,?,?,?,?,'local:///mnt/space') ON CONFLICT(account_id) WHERE kind='clara' DO NOTHING;

-- name: AgentResidentConversation :one
SELECT id,title,hide_details,cwd,updated_at,color,paused,model_alias,reasoning_effort,avatar_path FROM conversations
  WHERE account_id=? AND kind='clara';

-- name: UpdateAgentConversation :exec
UPDATE conversations SET title=?,archived=?,hide_details=?,updated_at=? WHERE id=?;

-- name: AgentHasActiveWork :one
SELECT CAST(EXISTS(SELECT 1 FROM runs r WHERE r.conversation_id=sqlc.arg(conversation_id) AND r.state IN ('queued','running'))
  OR EXISTS(SELECT 1 FROM context_operations o WHERE o.conversation_id=sqlc.arg(conversation_id) AND o.state='running') AS INTEGER) AS found;

-- name: DeleteAgentConversation :exec
DELETE FROM conversations WHERE id=?;

-- name: SaveTemporaryConversation :one
UPDATE conversations SET temporary=0, updated_at=sqlc.arg(updated_at),
  read_sequence=max(read_sequence, coalesce(
    (SELECT max(r.sequence) FROM sidebar_replies r WHERE r.conversation_id=conversations.id), 0))
WHERE id=sqlc.arg(id) AND account_id=sqlc.arg(account_id) AND temporary=1
RETURNING *;

-- name: IdleTemporaryConversations :many
SELECT c.id, CAST(coalesce((
  SELECT t.id FROM turns t WHERE t.conversation_id=c.id AND t.state IN ('queued','running')
), '') AS TEXT) AS turn_id
FROM conversations c WHERE c.temporary=1 AND c.updated_at<=sqlc.arg(inactive_since)
  AND NOT EXISTS(SELECT 1 FROM context_operations WHERE conversation_id=c.id AND state='running' AND turn_id='')
  AND coalesce((
    SELECT e.created_at FROM events e WHERE e.conversation_id=c.id ORDER BY e.sequence DESC LIMIT 1
  ), 0)<=sqlc.arg(inactive_since);

-- name: EmitAgentDeletionEvents :exec
INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
  SELECT DISTINCT source_agent_id,'','message','',sqlc.arg(created_at) FROM delegations WHERE target_id=sqlc.arg(conversation_id);

-- name: AgentHasUnconfirmedRun :one
SELECT CAST(EXISTS(SELECT 1 FROM runs
  WHERE conversation_id=? AND state='interrupted' AND acknowledged=0) AS INTEGER) AS blocked;

-- name: InsertAgentIncomingMessage :exec
INSERT INTO messages(id,conversation_id,turn_id,role,body,reply_to,attachments,created_at) VALUES(?,?,?,?,?,?,?,?);

-- name: AgentInboundBindingAuthorized :one
SELECT 1 FROM channel_bindings WHERE id=? AND account_id=? AND enabled=1 AND credential=?;

-- name: SetAgentIncomingMessageChannel :exec
UPDATE messages SET channel_id=sqlc.arg(binding_id),channel_label=(SELECT platform||' '||char(183)||' '||peer FROM channel_bindings WHERE channel_bindings.id=sqlc.arg(binding_id)) WHERE messages.id=sqlc.arg(message_id);

-- name: InsertAgentChannelInput :exec
INSERT INTO channel_inputs(message_id,binding_id,reply_key) VALUES(?,?,?);

-- name: AgentActiveRunDetails :one
SELECT id,state,checkpoint FROM runs WHERE conversation_id=? AND state IN ('queued','running');

-- name: StopAgentRun :exec
UPDATE runs SET state='stopped',finished_at=? WHERE id=?;

-- name: InsertAgentEvent :exec
INSERT INTO events(conversation_id,turn_id,kind,body,created_at) VALUES(?,?,?,?,?);

-- name: AgentRunnableOrdinaryRuns :many
SELECT t.id AS run_id,c.id AS conversation_id,c.account_id,c.title,c.kind,c.cwd,CAST(coalesce(t.plan_mode,c.plan_mode) AS INTEGER) AS plan_mode,t.model_alias,t.reasoning_effort FROM turns t
  JOIN conversations c ON t.conversation_id=c.id WHERE c.paused=0 AND t.state IN ('queued','running')
  AND NOT EXISTS (SELECT 1 FROM runs pending WHERE pending.conversation_id=c.id AND pending.state='interrupted' AND pending.acknowledged=0)
  AND NOT EXISTS (SELECT 1 FROM question_waits w WHERE w.turn_id=t.id AND w.resolved_at=0 AND w.deadline_ms=0)
  ORDER BY t.started_at,t.id;

-- name: AgentSpeechVoice :one
SELECT speech_voice FROM accounts WHERE id=?;

-- name: InsertAgentToolCallEvent :one
INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
SELECT r.conversation_id,r.id,'tool.call',sqlc.arg(body),sqlc.arg(created_at)
FROM runs r WHERE r.conversation_id=sqlc.arg(conversation_id) AND r.id=sqlc.arg(turn_id) AND r.state='running'
RETURNING sequence;

-- name: AgentToolCallDetails :one
SELECT e.body,CAST(coalesce((
  SELECT r.body FROM events r WHERE r.turn_id=e.turn_id AND r.conversation_id=e.conversation_id
  AND r.kind='tool.result' AND json_extract(r.body,'$.call')=e.sequence ORDER BY r.sequence DESC LIMIT 1
  ),'') AS TEXT) AS result FROM events e JOIN conversations c ON c.id=e.conversation_id
  WHERE e.sequence=sqlc.arg(sequence) AND e.kind='tool.call' AND c.id=sqlc.arg(conversation_id) AND c.account_id=sqlc.arg(account_id);

-- name: InsertAgentFileMessage :exec
INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES(?,?,?,?,?,?);

-- name: AgentOpenQuestionForAnswer :one
SELECT w.deadline_ms,w.resolved_at,w.answers,e.body FROM question_waits w
  JOIN events e ON e.sequence=w.sequence JOIN turns t ON t.id=w.turn_id JOIN conversations c ON c.id=w.conversation_id
  WHERE c.account_id=sqlc.arg(account_id) AND c.id=sqlc.arg(conversation_id)
  AND w.turn_id=sqlc.arg(turn_id) AND w.sequence=sqlc.arg(sequence)
  AND (w.deadline_ms>0 OR t.state='running' OR (w.resolved_at>0 AND w.answers<>''));

-- name: SetAgentWorkingDirectory :exec
UPDATE conversations SET cwd=? WHERE id=? AND account_id=?;

-- name: AgentMonthUsage :one
SELECT CAST(coalesce((SELECT tokens FROM usage_months WHERE account_id=? AND month=?),0) AS INTEGER) AS tokens;


-- name: RecordAgentMonthUsage :exec
INSERT INTO usage_months(account_id,month,tokens) VALUES(?,?,?)
  ON CONFLICT(account_id,month) DO UPDATE SET tokens=usage_months.tokens+excluded.tokens;

-- name: AgentChannelReplyKey :one
SELECT ci.reply_key FROM channel_inputs ci JOIN messages m ON m.id=ci.message_id
WHERE ci.binding_id=sqlc.arg(binding_id) AND m.conversation_id=sqlc.arg(conversation_id)
  AND (m.id=sqlc.arg(reply_to) OR sqlc.arg(reply_to)='')
ORDER BY m.sequence DESC LIMIT 1;

-- name: PauseAgentGoal :execrows
UPDATE goals SET state='paused' WHERE conversation_id=? AND state='active';

-- name: ResumeAgentGoal :execrows
UPDATE goals SET state='active',summary='',last_turn='' WHERE conversation_id=? AND state IN ('paused','blocked');

-- name: StopAgentGoal :execrows
UPDATE goals SET state='stopped' WHERE conversation_id=? AND state IN ('active','paused','blocked');

-- name: AcknowledgeOrdinaryInterruption :execrows
UPDATE turns SET acknowledged=1 WHERE turns.id=sqlc.arg(run_id)
AND turns.conversation_id=sqlc.arg(conversation_id) AND turns.state='interrupted'
AND EXISTS (SELECT 1 FROM conversations WHERE conversations.id=sqlc.arg(conversation_id) AND account_id=sqlc.arg(account_id));

-- name: AcknowledgeResidentInterruption :execrows
UPDATE resident_runs SET acknowledged=1 WHERE resident_runs.id=sqlc.arg(run_id)
AND resident_runs.conversation_id=sqlc.arg(conversation_id) AND resident_runs.state='interrupted'
AND EXISTS (SELECT 1 FROM conversations WHERE conversations.id=sqlc.arg(conversation_id) AND account_id=sqlc.arg(account_id));

-- name: AgentRetryRunCheckpoint :one
SELECT checkpoint,finished_at FROM turns WHERE conversation_id=sqlc.arg(conversation_id) AND id=sqlc.arg(turn_id);

-- name: AgentPreviousRetryCheckpoint :one
SELECT previous.checkpoint FROM turns previous
JOIN turns retried ON retried.conversation_id=previous.conversation_id AND retried.id=?
WHERE previous.rowid<retried.rowid AND previous.checkpoint IS NOT NULL
ORDER BY previous.rowid DESC LIMIT 1;

-- name: AgentRetryRunInputs :many
WITH inputs AS (
  SELECT m.id,m.sequence,CAST(coalesce(i.delivered,p.status='delivered',0) AS INTEGER) AS delivered
  FROM messages m LEFT JOIN turn_inputs i ON i.message_id=m.id AND i.turn_id=m.turn_id
    LEFT JOIN submissions p ON p.id=m.id
  WHERE m.conversation_id=sqlc.arg(conversation_id) AND m.turn_id=sqlc.arg(turn_id)
    AND (i.delivered=1 OR p.status IN ('queued','delivered'))
)
SELECT id,sequence,delivered FROM inputs
WHERE delivered=1 OR NOT EXISTS(SELECT 1 FROM inputs WHERE delivered=1)
ORDER BY sequence;

-- name: AgentRetryInheritedReply :one
SELECT reply.id,reply.sequence FROM messages reply
WHERE reply.conversation_id=sqlc.arg(conversation_id) AND reply.sequence<=sqlc.arg(branch_boundary)
  AND reply.turn_id='' AND reply.role='assistant'
  AND NOT EXISTS (SELECT 1 FROM messages newer WHERE newer.conversation_id=reply.conversation_id
    AND newer.sequence>reply.sequence AND newer.role IN ('assistant','user','clara','channel'))
ORDER BY reply.sequence DESC LIMIT 1;

-- name: AgentRetryInheritedInputs :many
SELECT input.id,input.sequence,input.role FROM messages input
WHERE input.conversation_id=sqlc.arg(conversation_id) AND input.turn_id='' AND input.sequence<sqlc.arg(reply_sequence)
  AND input.sequence>coalesce((SELECT max(m.sequence) FROM messages m
    WHERE m.conversation_id=input.conversation_id AND m.sequence<sqlc.arg(reply_sequence)
      AND (m.role='assistant' OR m.turn_id<>'')),0)
  AND input.role IN ('user','channel','clara') ORDER BY input.sequence;

-- name: AgentRetryVisiblePrefix :many
SELECT id,role,channel_id,created_at,body,attachments,question_quote FROM (
  SELECT m.id,m.sequence,m.role,m.channel_id,m.created_at,m.attachments,m.question_quote,
    CAST(CASE WHEN CAST(sqlc.arg(project_workspace) AS INTEGER)<>0 AND p.skills<>'[]' THEN p.draft ELSE m.body END AS TEXT) AS body
  FROM messages m LEFT JOIN submissions p ON p.id=m.id
  WHERE m.conversation_id=sqlc.arg(conversation_id)
    AND (m.sequence<sqlc.arg(before_sequence) OR (m.turn_id<>'' AND EXISTS (
      SELECT 1 FROM turns previous JOIN turns retried ON retried.conversation_id=previous.conversation_id
      WHERE previous.id=m.turn_id AND retried.id=sqlc.arg(turn_id) AND previous.rowid<retried.rowid
    ))) AND (CAST(sqlc.arg(turn_id) AS TEXT)='' OR m.turn_id<>sqlc.arg(turn_id))
    AND m.role IN ('user','assistant','clara','channel') AND (p.id IS NULL OR p.status='delivered')
  ORDER BY m.sequence DESC LIMIT 200
) ORDER BY sequence;

-- name: ReattachAgentRetryInput :exec
UPDATE messages SET turn_id=sqlc.arg(turn_id) WHERE id=sqlc.arg(message_id) AND conversation_id=sqlc.arg(conversation_id);

-- name: DiscardAgentRetryRunMessages :many
DELETE FROM messages WHERE conversation_id=sqlc.arg(conversation_id) AND turn_id=sqlc.arg(turn_id)
  AND role IN ('assistant','attachment') RETURNING id;

-- name: DiscardAgentRetryInheritedMessages :many
DELETE FROM messages WHERE messages.conversation_id=sqlc.arg(conversation_id) AND messages.turn_id=''
  AND (messages.id=sqlc.arg(reply_id) OR (messages.role='attachment' AND messages.sequence>coalesce((
    SELECT max(m.sequence) FROM messages m WHERE m.conversation_id=sqlc.arg(conversation_id)
      AND m.sequence<sqlc.arg(reply_sequence) AND (m.role='assistant' OR m.turn_id<>'')
  ),0))) RETURNING id;

-- name: ClearAgentRetryMessageReference :exec
UPDATE messages SET reply_to='' WHERE conversation_id=sqlc.arg(conversation_id) AND reply_to=sqlc.arg(removed_id);

-- name: ClearAgentRetrySubmissionReference :exec
UPDATE submissions SET reply_to='' WHERE conversation_id=sqlc.arg(conversation_id) AND reply_to=sqlc.arg(removed_id);

-- name: DiscardAgentRetryRunEvents :exec
DELETE FROM events WHERE conversation_id=sqlc.arg(conversation_id) AND turn_id=sqlc.arg(turn_id);

-- name: DiscardAgentRetryContextOperations :exec
DELETE FROM context_operations WHERE conversation_id=sqlc.arg(conversation_id)
  AND ((CAST(sqlc.arg(turn_id) AS TEXT)<>'' AND turn_id=sqlc.arg(turn_id))
    OR (turn_id='' AND ((CAST(sqlc.arg(after_sequence) AS INTEGER)>0 AND after_message_sequence>=sqlc.arg(after_sequence))
      OR (CAST(sqlc.arg(after_time) AS INTEGER)>0 AND started_at>=sqlc.arg(after_time)))));

-- name: DiscardAgentRetryRun :exec
DELETE FROM turns WHERE conversation_id=sqlc.arg(conversation_id) AND id=sqlc.arg(turn_id);

-- name: ResetAgentRetryTitle :exec
UPDATE conversation_title_jobs SET turn_id=NULL,message_id=NULL
WHERE conversation_id=sqlc.arg(conversation_id) AND turn_id=sqlc.arg(turn_id);

-- name: SetAgentRetryGoalTurn :exec
UPDATE goals SET last_turn=sqlc.arg(replacement_turn)
WHERE conversation_id=sqlc.arg(conversation_id) AND last_turn=sqlc.arg(previous_turn);

-- name: InsertRunningAgentEvent :exec
INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
SELECT r.conversation_id,r.id,sqlc.arg(kind),sqlc.arg(body),sqlc.arg(created_at)
FROM runs r WHERE r.id=sqlc.arg(turn_id) AND r.conversation_id=sqlc.arg(conversation_id) AND r.state='running';
