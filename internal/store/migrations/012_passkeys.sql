-- Passkeys (Dec 9): the WebAuthn credentials a device registered, so risky
-- commands can ask for a fresh confirmation. The credential is the library's
-- own JSON, kept opaque here. A credential ID belongs to one device, and a
-- device can have several.
CREATE TABLE passkeys (
    credential_id bytea PRIMARY KEY,
    device_hash bytea NOT NULL,
    name text NOT NULL,
    credential jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);

CREATE INDEX passkeys_by_device ON passkeys (device_hash);
