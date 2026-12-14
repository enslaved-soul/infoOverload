-- With several query replicas, the one running a deletion refreshes heartbeat_at while it works. Another replica
-- picks up a running deletion only when the heartbeat stops (its replica was stopped or crashed), never one
-- that is still in progress.
ALTER TABLE data_deletions ADD COLUMN heartbeat_at timestamptz;
