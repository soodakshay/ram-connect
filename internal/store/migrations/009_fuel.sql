-- Fuel from each of the truck's reports, so the app can spot fill-ups and
-- the owner can say what they cost (Dec 8). Readings are kept 365 days. Fuel
-- isn't a place, so none of this is sealed.
CREATE TABLE fuel_readings (
    vin text NOT NULL,
    reported_at timestamptz NOT NULL,
    percent double precision,
    litres double precision,
    odometer double precision,
    PRIMARY KEY (vin, reported_at)
);

-- A fill-up the owner priced, hid, or added himself. Ones spotted in the
-- readings get a row only once he does something with them; their time is
-- the reading that showed the tank fuller, which is how they're matched.
CREATE TABLE fill_ups (
    vin text NOT NULL,
    at timestamptz NOT NULL,
    manual boolean NOT NULL DEFAULT false,
    litres double precision,
    odometer double precision,
    price_per_litre double precision,
    total_paid double precision,
    dismissed boolean NOT NULL DEFAULT false,
    PRIMARY KEY (vin, at)
);

CREATE TABLE fuel_settings (
    vin text PRIMARY KEY,
    tank_litres double precision,
    currency text NOT NULL
);
