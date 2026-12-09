-- Trips now keep where they started and ended and the route between
-- (the owner asked to see them, Dec 8), so they're sealed like the session.
-- Trips saved before had no places; they're dropped and read from Ram again.
DELETE FROM trips;
ALTER TABLE trips DROP COLUMN trip;
ALTER TABLE trips ADD COLUMN sealed bytea NOT NULL;
