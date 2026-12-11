#!/usr/bin/env bash
# Moves a machine set up before the rename to ram-connect (Dec 11) onto the
# new names, keeping every secret and the database. Safe to run again: it
# does nothing once the move is done.
#
#   ~/.config/ram-remote  -> ~/.config/ram-connect  (RAM_REMOTE_ -> RAM_CONNECT_
#                                                    in its .env files)
#   compose project ram-remote is stopped, its volume kept: the compose file
#   names that same volume, so the new project picks up the same database.
#
# DOCKER is how to run docker here ("sudo -n docker" in the VM).
set -euo pipefail

DOCKER="${DOCKER:-docker}"
OLD_DIR="$HOME/.config/ram-remote"
NEW_DIR="$HOME/.config/ram-connect"

move_config_dir() {
  if [ -d "$OLD_DIR" ] && [ ! -e "$NEW_DIR" ]; then
    mv "$OLD_DIR" "$NEW_DIR"
    echo "Moved $OLD_DIR to $NEW_DIR"
  fi
}

# rename_variables keeps each file's mode 0600: the new copy is written
# under umask 077 and moved over the old one.
rename_variables() {
  [ -d "$NEW_DIR" ] || return 0
  local file
  for file in "$NEW_DIR"/*.env; do
    [ -f "$file" ] || continue
    grep -q 'RAM_REMOTE_' "$file" || continue
    (umask 077 && sed 's/RAM_REMOTE_/RAM_CONNECT_/g' "$file" > "$file.new")
    mv "$file.new" "$file"
    echo "Renamed the settings in $file"
  done
}

# stop_old_project leaves volumes alone: no -v.
stop_old_project() {
  $DOCKER info >/dev/null 2>&1 || return 0
  if [ -n "$($DOCKER ps -aq --filter label=com.docker.compose.project=ram-remote)" ]; then
    $DOCKER compose -p ram-remote down --remove-orphans
    echo "Stopped the old ram-remote containers; the database volume is kept"
  fi
}

move_config_dir
rename_variables
stop_old_project
