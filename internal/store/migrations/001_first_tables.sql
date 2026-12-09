-- Devices that signed in, by the SHA-256 of their cookie. The cookie itself
-- is never stored.
CREATE TABLE devices (
    token_hash bytea PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

-- The one Ram session, sealed with AES-256-GCM. The key isn't in the
-- database.
CREATE TABLE ram_session (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    sealed bytea NOT NULL,
    saved_at timestamptz NOT NULL DEFAULT now()
);

-- Finished trips, which never change once Ram has them. Places are never
-- part of them.
CREATE TABLE trips (
    vin text NOT NULL,
    number integer NOT NULL,
    trip jsonb NOT NULL,
    saved_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (vin, number)
);
