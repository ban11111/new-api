-- Only after stopping the upstream timer, waiting for its service to exit
-- and confirming that the legacy scheduler is available.
BEGIN;
SET LOCAL lock_timeout = '3s';
DO $$
DECLARE
    lease upstream_snapshots%ROWTYPE;
BEGIN
    SELECT * INTO STRICT lease FROM upstream_snapshots WHERE channel_id = -1 FOR UPDATE;
    IF lease.catalog_at >= extract(epoch FROM clock_timestamp()) THEN
        RAISE EXCEPTION 'upstream synchronization still active';
    END IF;
    UPDATE upstream_snapshots
       SET attempt = lease.attempt, quotes_at = lease.quotes_at, catalog_at = 0
     WHERE channel_id = 0 AND attempt = 9223372036854775807 AND quotes_at = 9223372036854775807;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'legacy lease changed';
    END IF;
    DELETE FROM upstream_snapshots WHERE channel_id = -1;
END $$;
COMMIT;
