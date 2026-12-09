-- Where the plate sits on Ram's picture of the truck, set by dragging it
-- in the app (Dec 8), since only the person looking can see where the
-- bumper is. x and y are the plate's centre and width its width, all as
-- fractions of the picture; turn and tilt are degrees. All five or none:
-- none means the app's own guess.
ALTER TABLE plates
    ADD COLUMN mount_x double precision,
    ADD COLUMN mount_y double precision,
    ADD COLUMN mount_width double precision,
    ADD COLUMN mount_turn double precision,
    ADD COLUMN mount_tilt double precision,
    ADD CONSTRAINT plates_mount_whole
        CHECK (num_nulls(mount_x, mount_y, mount_width, mount_turn, mount_tilt) IN (0, 5));
