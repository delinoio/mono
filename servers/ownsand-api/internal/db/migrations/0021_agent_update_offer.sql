-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE devices ADD COLUMN update_offer_id uuid;

-- Scrub the offer with the other inventory on device removal.
-- +goose StatementBegin
CREATE FUNCTION scrub_removed_device_update_offer() RETURNS trigger AS $$
BEGIN
    NEW.update_offer_id := NULL;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER devices_scrub_removed_update_offer
    BEFORE INSERT OR UPDATE ON devices
    FOR EACH ROW WHEN (NEW.state = 3)
    EXECUTE FUNCTION scrub_removed_device_update_offer();
