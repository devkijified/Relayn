RelaynHost is a role of the one mover program, not a separate codebase.
These are the files that are the Host's own: the Windows service, the
self-planting, the anchor self-update, the headless engine, and the two
doors (the background desktop and the screen viewer) with their helpers.

Both doors are born the same way now: the service starts their child
processes inside the signed in user's session through the shared birth
launcher (view_birth_windows.go). The background desktop is imaged by
the PrintWindow composite in deskcapture_windows.go; the screen viewer
uses the shared capture chain in gdicapture_windows.go. The viewprobe
files are the birth-twin diagnostic: a capture test started through the
exact helper route, reporting every step.

The rest of the Host (entry point, configuration, cloud client, screens)
is shared with the other roles and lives in the mover folder. Changes
belong in mover/cmd/mover/ in the real tree; this folder is a reading
copy, gathered so the Host can be handed over on its own.
