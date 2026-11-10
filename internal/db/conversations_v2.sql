ALTER TABLE turns ADD COLUMN plan_mode INTEGER CHECK (plan_mode IN (0,1));
ALTER TABLE messages ADD COLUMN disliked INTEGER NOT NULL DEFAULT 0 CHECK (disliked IN (0,1));
ALTER TABLE messages ADD COLUMN plan_proposal INTEGER NOT NULL DEFAULT 0 CHECK (plan_proposal IN (0,1));
CREATE INDEX events_turn ON events(turn_id, sequence);
