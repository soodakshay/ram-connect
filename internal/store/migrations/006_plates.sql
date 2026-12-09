-- The truck's licence plate, typed into the app (the owner, Dec 8), so it can
-- be drawn on the truck. One per VIN. Personal, so it's never logged, but
-- not a place, so not sealed.
CREATE TABLE plates (
    vin text PRIMARY KEY,
    plate text NOT NULL,
    set_at timestamptz NOT NULL DEFAULT now()
);
