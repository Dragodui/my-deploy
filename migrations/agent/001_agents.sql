CREATE TABLE IF NOT EXISTS agents (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL,
    token       TEXT UNIQUE NOT NULL,  
    name        TEXT NOT NULL,        
    machine_id  TEXT NOT NULL,       
    last_seen   TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(user_id, machine_id)
);
CREATE INDEX IF NOT EXISTS idx_agents_token ON agents(token);