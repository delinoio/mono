-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE hybrid_installations ADD COLUMN receipt_count bigint NOT NULL DEFAULT 0 CHECK (receipt_count >= 0);

-- The database counts, so that a replica of the previous release, which can
-- still deliver during a rollout, cannot store an uncounted receipt. A retry
-- of a stored event ID inserts no row and does not fire the trigger.
-- +goose StatementBegin
CREATE FUNCTION count_hybrid_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE hybrid_installations SET receipt_count = receipt_count + 1 WHERE id = NEW.installation_id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER hybrid_receipt_counted AFTER INSERT ON hybrid_receipts
    FOR EACH ROW EXECUTE FUNCTION count_hybrid_receipt();

UPDATE hybrid_installations SET receipt_count =
    (SELECT count(*) FROM hybrid_receipts WHERE installation_id = hybrid_installations.id);
