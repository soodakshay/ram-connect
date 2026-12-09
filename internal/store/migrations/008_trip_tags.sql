-- the owner's own tag on a trip, work or personal, and a short purpose note,
-- for the mileage log (Dec 8). The note may name a client or a place, so
-- it's sealed like the trips; the tag alone says nothing about where the
-- truck went.
CREATE TABLE trip_tags (
    vin text NOT NULL,
    number integer NOT NULL,
    purpose text NOT NULL CHECK (purpose IN ('work', 'personal', '')),
    sealed_note bytea,
    set_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (vin, number)
);
