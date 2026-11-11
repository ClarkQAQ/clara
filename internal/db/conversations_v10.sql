CREATE TABLE resident_retired_runs (
  run_id TEXT PRIMARY KEY REFERENCES resident_runs(id) ON DELETE CASCADE,
  reason TEXT NOT NULL CHECK(reason IN ('plan','goal'))
);

CREATE INDEX resident_events_run ON resident_events(run_id, delivered, kind);

-- Identify runs before retiring their flags and undelivered events. A delivered
-- goal may already have affected a mixed run's checkpoint.
INSERT INTO resident_retired_runs(run_id, reason)
SELECT r.id, CASE WHEN r.plan_mode = 1 THEN 'plan' ELSE 'goal' END
FROM resident_runs r WHERE r.state IN ('queued', 'running') AND (
  r.plan_mode = 1 OR EXISTS (
    SELECT 1 FROM resident_events e WHERE e.run_id = r.id AND e.kind = 'goal' AND e.delivered = 1
  ) OR (
    EXISTS (SELECT 1 FROM resident_events e WHERE e.run_id = r.id AND e.kind = 'goal')
    AND NOT EXISTS (SELECT 1 FROM resident_events e WHERE e.run_id = r.id AND e.kind <> 'goal')
    AND NOT EXISTS (
      SELECT 1 FROM turn_inputs i JOIN messages m ON m.id = i.message_id
      WHERE i.turn_id = r.id AND m.role <> 'goal'
    )
  )
);

UPDATE conversations SET queue_paused = 1, queue_version = queue_version + 1
WHERE kind = 'clara' AND queue_paused = 0 AND id IN (
  SELECT conversation_id FROM submissions WHERE status = 'queued' AND plan_mode = 1
);

UPDATE conversations SET plan_mode = 0
WHERE kind = 'clara' AND plan_mode <> 0;

UPDATE resident_runs SET plan_mode = 0
WHERE state IN ('queued', 'running') AND plan_mode = 1;

UPDATE submissions SET plan_mode = 0
WHERE conversation_id IN (SELECT id FROM resident_agents) AND plan_mode <> 0;

UPDATE goals SET state = 'stopped'
WHERE conversation_id IN (SELECT id FROM resident_agents)
  AND state IN ('active', 'paused', 'blocked');

UPDATE resident_runs
SET state = 'stopped', error = '持续目标已停用。',
    finished_at = max(started_at, CAST(unixepoch('subsec') * 1000 AS INTEGER))
WHERE id IN (SELECT run_id FROM resident_retired_runs WHERE reason = 'goal')
  AND state = 'queued' AND (checkpoint IS NULL OR length(checkpoint) = 0)
  AND NOT EXISTS (SELECT 1 FROM resident_events e WHERE e.run_id = resident_runs.id AND e.kind <> 'goal')
  AND NOT EXISTS (
    SELECT 1 FROM turn_inputs i JOIN messages m ON m.id = i.message_id
    WHERE i.turn_id = resident_runs.id AND m.role <> 'goal'
  );

UPDATE resident_events SET delivered = 1, run_id = ''
WHERE kind = 'goal' AND delivered = 0;
