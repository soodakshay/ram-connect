-- Ram's trip numbers outgrew a 32-bit integer: on Dec 9 it answered a trip
-- as 4490001229, past the 2147483647 an integer holds, so saving the trip
-- failed. Trips and their tags keep the number as a bigint now.
ALTER TABLE trips ALTER COLUMN number TYPE bigint;
ALTER TABLE trip_tags ALTER COLUMN number TYPE bigint;
