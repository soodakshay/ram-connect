-- Commands sent from the app or the warm-up schedule, for the activity
-- list: what was asked, by whom, and how it went. Never a PIN or a token.
CREATE TABLE command_log (
    vin text NOT NULL,
    command_id text NOT NULL,
    action text NOT NULL,
    sender text NOT NULL,
    sent_at timestamptz NOT NULL,
    state text NOT NULL,
    ram_status text NOT NULL DEFAULT '',
    finished_at timestamptz,
    PRIMARY KEY (vin, command_id)
);

CREATE INDEX command_log_newest ON command_log (vin, sent_at DESC);
