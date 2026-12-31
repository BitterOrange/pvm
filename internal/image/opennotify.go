package image

// OpenNotifyScript runs as root under bash and installs pvm's startup
// notification wrappers so apps launched from :100 notify Xpra's startup
// tracker immediately. It uses dpkg-divert for /usr/bin/xdg-open and
// /usr/local/bin wrappers for exo-open and gio. All notification sends
// are non-blocking and strictly fail-open.
const OpenNotifyScript = `set -eu
install -d -m 0755 /usr/lib/pvm /usr/local/bin
put() { # put <mode> <path> with stdin, unless it is there already
  cat > "$2.new"
  chmod "$1" "$2.new"
  if cmp -s "$2.new" "$2"; then rm -f "$2.new"; else mv -f "$2.new" "$2"; fi
}
put 0755 /usr/lib/pvm/open-notify <<'PVM_EOF'
` + openNotifyBin + `PVM_EOF
put 0755 /usr/lib/pvm/xdg-open-guard <<'PVM_EOF'
` + xdgOpenGuard + `PVM_EOF
if [ -e /usr/bin/xdg-open.real ] || [ -e /usr/bin/xdg-open ]; then
  if ! dpkg-divert --list /usr/bin/xdg-open | grep -q /usr/bin/xdg-open.real; then
    dpkg-divert --local --quiet --rename --divert /usr/bin/xdg-open.real --add /usr/bin/xdg-open
  fi
  cmp -s /usr/lib/pvm/xdg-open-guard /usr/bin/xdg-open || install -m 0755 /usr/lib/pvm/xdg-open-guard /usr/bin/xdg-open
fi
if [ -x /usr/bin/exo-open ]; then
  put 0755 /usr/local/bin/exo-open <<'PVM_EOF'
` + exoOpenGuard + `PVM_EOF
fi
if [ -x /usr/bin/gio ]; then
  put 0755 /usr/local/bin/gio <<'PVM_EOF'
` + gioGuard + `PVM_EOF
fi
`

const openNotifyBin = `#!/usr/bin/python3 -S
import os
import socket
import sys

if len(sys.argv) != 3 or sys.argv[1] not in ("new", "remove") or not sys.argv[2]:
    sys.exit(0)
runtime = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"
path = os.path.join(runtime, "pvm", "startup-100.sock")
try:
    sock = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
    sock.setblocking(False)
    try:
        sock.sendto(f"{sys.argv[1]} {sys.argv[2]}".encode("utf-8"), path)
    finally:
        sock.close()
except OSError:
    pass
`

const xdgOpenGuard = `#!/bin/bash
if [ $# -gt 0 ] && [ -z "${PVM_DESKTOP:-}" ] && { [ "${DISPLAY:-}" = ":100" ] || [ "${DISPLAY:-}" = ":100.0" ]; }; then
  case "$1" in
    -*) ;;
    *)
      now=$(date +%s 2>/dev/null || echo 0)
      prev=${PVM_OPEN_TS:-0}
      case "$prev" in ''|*[!0-9]*) prev=0 ;; esac
      if [ "$now" -eq 0 ] || [ $((now - prev)) -ge 2 ] || [ "$prev" -gt "$now" ]; then
        PVM_OPEN_TS="$now"
        export PVM_OPEN_TS
        sid="pvm-$$-$(date +%s%N 2>/dev/null || echo "$now")"
        export DESKTOP_STARTUP_ID="$sid"
        (/usr/lib/pvm/open-notify new "$sid" >/dev/null 2>&1 &)
      fi
      ;;
  esac
fi
exec -a "$0" /usr/bin/xdg-open.real "$@"
`

const exoOpenGuard = `#!/bin/bash
if [ $# -gt 0 ] && [ -z "${PVM_DESKTOP:-}" ] && { [ "${DISPLAY:-}" = ":100" ] || [ "${DISPLAY:-}" = ":100.0" ]; }; then
  case "$1" in
    -*) ;;
    *)
      now=$(date +%s 2>/dev/null || echo 0)
      prev=${PVM_OPEN_TS:-0}
      case "$prev" in ''|*[!0-9]*) prev=0 ;; esac
      if [ "$now" -eq 0 ] || [ $((now - prev)) -ge 2 ] || [ "$prev" -gt "$now" ]; then
        sid="pvm-$$-$(date +%s%N 2>/dev/null || echo "$now")"
        export DESKTOP_STARTUP_ID="$sid"
        (/usr/lib/pvm/open-notify new "$sid" >/dev/null 2>&1 &)
      fi
      ;;
  esac
fi
unset PVM_OPEN_TS
exec /usr/bin/exo-open "$@"
`

const gioGuard = `#!/bin/bash
if [ "${1:-}" = open ] && [ $# -ge 2 ] && [ -z "${PVM_DESKTOP:-}" ] && { [ "${DISPLAY:-}" = ":100" ] || [ "${DISPLAY:-}" = ":100.0" ]; }; then
  case "$2" in
    -*) ;;
    *)
      now=$(date +%s 2>/dev/null || echo 0)
      prev=${PVM_OPEN_TS:-0}
      case "$prev" in ''|*[!0-9]*) prev=0 ;; esac
      if [ "$now" -eq 0 ] || [ $((now - prev)) -ge 2 ] || [ "$prev" -gt "$now" ]; then
        sid="pvm-$$-$(date +%s%N 2>/dev/null || echo "$now")"
        export DESKTOP_STARTUP_ID="$sid"
        (/usr/lib/pvm/open-notify new "$sid" >/dev/null 2>&1 &)
      fi
      ;;
  esac
fi
unset PVM_OPEN_TS
exec /usr/bin/gio "$@"
`
