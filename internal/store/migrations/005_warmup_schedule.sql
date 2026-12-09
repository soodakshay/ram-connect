-- The morning warm-up plan set in the app (the owner, Dec 8). One row.
-- last_run_day is the local date the scheduler last acted on; it's written
-- before anything is sent, so a restart can't start the truck twice in a
-- day. A start time isn't a place, so it isn't sealed.
CREATE TABLE warmup_schedule (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled boolean NOT NULL,
    start_time text NOT NULL,
    days text[] NOT NULL,
    time_zone text NOT NULL,
    below_celsius double precision NOT NULL,
    last_run_day text,
    last_outcome jsonb,
    saved_at timestamptz NOT NULL DEFAULT now()
);
