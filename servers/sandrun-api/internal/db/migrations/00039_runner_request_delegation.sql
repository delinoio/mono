-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE runners ADD COLUMN request_delegated boolean;

-- Backfill only bindings with a matching request. A missing request leaves
-- the classification unknown. The table lock excludes concurrent runner
-- writes, and the backfill must not replay unchanged runners to queue watches.
ALTER TABLE runners DISABLE TRIGGER runners_touch;
UPDATE runners AS runner
SET request_delegated = request.session_client <> ''
FROM requests AS request
WHERE runner.request_id = request.request_id AND runner.organization_id = request.organization_id;
ALTER TABLE runners ENABLE TRIGGER runners_touch;

-- Capture the classification in the binding transaction. A trigger also
-- covers writes from older instances during a rollout or rollback.
-- +goose StatementBegin
CREATE FUNCTION runner_classify_request() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' OR NEW.request_id IS DISTINCT FROM OLD.request_id THEN
        SELECT session_client <> '' INTO NEW.request_delegated
        FROM requests
        WHERE request_id = NEW.request_id AND organization_id = NEW.organization_id;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER runners_classify_request BEFORE INSERT OR UPDATE OF request_id ON runners
    FOR EACH ROW EXECUTE FUNCTION runner_classify_request();
