ALTER TABLE holds ADD COLUMN client text;

CREATE INDEX holds_active_client ON holds (client) WHERE status = 'active';
