-- Service reminders (Dec 8): what the owner wants reminding of and how often,
-- and when he last had each done. The defaults are common intervals, not
-- Ram's: he edits them to match his owner's manual. A note can name a shop,
-- so it's sealed; the rest isn't a place or a secret.
CREATE TABLE service_items (
    id bigserial PRIMARY KEY,
    vin text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('oil', 'tire_rotation', 'engine_air_filter',
        'cabin_air_filter', 'brakes', 'custom')),
    name text NOT NULL,
    interval_km double precision CHECK (interval_km > 0),
    interval_months integer CHECK (interval_months > 0),
    enabled boolean NOT NULL DEFAULT true
);

-- One of each built-in kind per truck, so adding the defaults twice adds
-- nothing. Custom ones can be as many as he likes.
CREATE UNIQUE INDEX service_items_one_of_each_kind ON service_items (vin, kind) WHERE kind <> 'custom';

CREATE TABLE service_records (
    id bigserial PRIMARY KEY,
    item_id bigint NOT NULL REFERENCES service_items (id) ON DELETE CASCADE,
    done_on date NOT NULL,
    odometer double precision,
    sealed_note bytea
);

CREATE INDEX service_records_by_item ON service_records (item_id, done_on);
