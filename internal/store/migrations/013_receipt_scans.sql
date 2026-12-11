-- Receipt scans (Dec 11): photos of fuel receipts waiting for the receipt
-- reader (a vision model on the home server), and what it read off them. A
-- receipt names the station, so with its time the photo is a place: it's
-- sealed ("ram-connect receipt photo v1") and dropped once read. The numbers
-- and the receipt's printed time aren't places, so they're kept as they are,
-- like fill_ups. fill_up_id is the spotted fill-up the photo was taken for,
-- when the owner scanned it from the home card's "What did it cost?".
CREATE TABLE receipt_scans (
    id bigserial PRIMARY KEY,
    vin text NOT NULL,
    fill_up_id bigint,
    status text NOT NULL,
    sealed_photo bytea,
    attempts integer NOT NULL DEFAULT 0,
    try_after timestamptz NOT NULL,
    scanned_at timestamptz NOT NULL,
    total_paid double precision,
    litres double precision,
    price_per_litre double precision,
    receipt_time text,
    failure text
);

CREATE INDEX receipt_scans_waiting ON receipt_scans (try_after, id) WHERE status = 'waiting';
CREATE INDEX receipt_scans_by_vin ON receipt_scans (vin, scanned_at);
