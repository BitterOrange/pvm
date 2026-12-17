home=$(getent passwd "$PVM_USER" | cut -d: -f6)
rm -f /usr/local/bin/codex "$home/.local/bin/codex"
