-- The 12-volt battery as each of the truck's reports gave it, so the app
-- can show how it's trending (the owner, Dec 8: the truck turned vent down
-- over its battery charge). Kept for 180 days. Not a place, so not sealed.
CREATE TABLE battery_readings (
    vin text NOT NULL,
    reported_at timestamptz NOT NULL,
    charge double precision,
    volts double precision,
    PRIMARY KEY (vin, reported_at)
);
