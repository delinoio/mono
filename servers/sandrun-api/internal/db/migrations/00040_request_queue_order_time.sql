-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Effective queue time of a request for the ListRequests order and its page
-- tokens. A resume of a dev session stores its resume time here and keeps it
-- when the resume starts or the session returns to PAUSED, so the position of
-- a request does not move backward across a pagination boundary. NULL means
-- that an older instance wrote the row: readers fall back to the resume queue
-- time and then to the queue time. The previous release ignores the column;
-- keep it when rolling back the application.
ALTER TABLE requests ADD COLUMN queue_order_time timestamptz;

-- Backfill the rows of the previous release. The touch trigger stays off,
-- because the backfill changes no observable request state and must not
-- advance change_seq or watch_xact_id, which would replay every request to the
-- watchers. The table lock of the migration excludes concurrent writes in the
-- meantime.
ALTER TABLE requests DISABLE TRIGGER requests_touch;
UPDATE requests SET queue_order_time = CASE
    WHEN state IN (10, 11) THEN COALESCE(resume_queue_time, queue_time)
    ELSE queue_time
END;
ALTER TABLE requests ENABLE TRIGGER requests_touch;

-- Keep queue_order_time in step with resume writes of older instances during
-- a deployment overlap. Their resume updates change resume_queue_time without
-- queue_order_time, and their clear of the resume fields must keep the latest
-- resume time rather than revert to the creation queue time. New instances set
-- queue_order_time themselves, so an explicit change wins.
-- +goose StatementBegin
CREATE FUNCTION request_sync_queue_order_time() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.queue_order_time IS NULL THEN
            NEW.queue_order_time := COALESCE(NEW.resume_queue_time, NEW.queue_time);
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.queue_order_time IS NOT DISTINCT FROM OLD.queue_order_time
        AND NEW.resume_queue_time IS DISTINCT FROM OLD.resume_queue_time THEN
        IF NEW.resume_queue_time IS NOT NULL THEN
            NEW.queue_order_time := NEW.resume_queue_time;
        ELSIF OLD.resume_queue_time IS NOT NULL THEN
            NEW.queue_order_time := OLD.resume_queue_time;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER requests_sync_queue_order_time BEFORE INSERT OR UPDATE ON requests
    FOR EACH ROW EXECUTE FUNCTION request_sync_queue_order_time();
