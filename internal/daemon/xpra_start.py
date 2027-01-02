# pvm starts the Xpra server through this file, which changes eight
# things in it before it runs, and one in its audio processes.
#
# Text a host input method commits, such as Chinese from Microsoft Pinyin,
# arrives as a key press with keycode 0, the character as its string and
# a name such as U+FF08. The server only presses keycodes its keymap has,
# so it dropped most of them, and read some names as the X keysym of the
# same number: U+FF08, a full-width parenthesis, pressed BackSpace.
# Xpra runs ibus-daemon for the display and the apps use it, so pvm adds
# an ibus engine that lets every key through and commits such text into
# the focused app as a whole: no keycode is borrowed, and the modifiers
# still held, such as Shift for a full-width parenthesis, do not touch it.
# An app without ibus gets the text typed with xdotool, which needs one
# empty keycode to borrow for each character; 254 (XF86WWAN) is cleared
# for it, as the full keymap leaves none.
#
# The engine also hears where the focused app's text cursor is, and sends
# it to the client as the window metadata "pvm-caret": the client pvm
# ships places the host input method's window there. It also sends
# "pvm-ime" (focused, seq) so the Windows client can open the touch
# keyboard after a finger tap lands in an editable text field. Other
# clients keep those keys unused. Chromium, and so Electron apps such as
# Claude Desktop,
# tells ibus where its cursor is only while it handles a key, and the keys
# of a host input method never reach it: after a left click, a text field
# taking the focus and committed text, the server presses Control, which
# the engine eats, so that the app tells it. Any key but Control, Alt or
# Meta counts in Chromium as keyboard use, after which an element a page
# focuses itself on a click gets its focus ring.
#
# A maximum window size larger than any screen is dropped: the Windows
# client applied it and removed the window's maximize button, and GTK
# gives Firefox 16366x16337.
#
# A fullscreen window has no frame. The server gave every window the
# frame of the client's windows (_NET_FRAME_EXTENTS such as 7, 7, 30, 7)
# and kept it in fullscreen, so Firefox laid out its page 14 px wider
# and 37 px taller than the window: a fullscreen video was cut off
# at the right and bottom, its controls with it. The window models need
# the X display, so they are patched as the server imports them.
#
# The X screen has the client's monitors. Xvfb and Xvnc have one output,
# so the screen was one monitor as large as all of the host's together: a
# menu near the edge of the lower one ran into the area that no host
# monitor shows, and apps centred new windows across both. The monitors
# are set as RandR monitors before the screen is resized for the client,
# because apps read them again when the screen's size changes, not when
# only the monitors do; each names the one output, as GTK leaves out a
# monitor without one.
#
# A dialog that does not place itself, or asks for 0, 0, opens centred on
# the window it belongs to (WM_TRANSIENT_FOR), or on the monitor under the
# pointer if it belongs to none, and inside that monitor. The X screen has
# no window manager to place it, and the server reads the position from
# the size hints, where it is obsolete and 0, 0: dialogs opened in the top
# left corner of the screen.
#
# On Xtigervnc, which pvm runs in place of Xvfb for a virgl GPU's DRI3,
# the screen takes the client's size, as on Xvfb: the server resized only
# outputs it knew as virtual and named "VNC-0" not among them, so it
# picked the nearest size Xvnc listed. While the server runs, a client
# that does nothing stays on Xvnc's private RFB socket (PVM_RFB_HOLD):
# without one TigerVNC ticks its frame clock at 1 Hz, so vsynced OpenGL
# apps drew a frame a second. It asks for desktop size changes, which
# TigerVNC requires of a client to keep it when the screen is resized.
#
# Small updates, and the first update after a pause, go out lossless as
# rgb. At pvm's fixed quality Xpra sent every update lossy and the same
# area lossless again at least 100 ms after the window stopped changing,
# so a selection being dragged trailed the pointer and sharpened late.
# Larger updates are judged as they are encoded: lz4 compresses rows
# spread over the update, and if they shrink to a quarter or less, as text
# does, the update goes out as rgb instead of jpeg or webp. Chrome
# scrolling text at 1600x900 then took about 30 ms a frame where jpeg took
# 80, sent 0.8 MB where jpeg sent 1.1 to 1.4, and reached the client at 20
# frames a second instead of 11. Photos and video stay jpeg.
#
# Xpra starts its audio processes through this file too
# (XPRA_AUDIO_COMMAND), and the sound the VM plays is read every 50 ms and
# goes out in 60 ms Opus frames instead of 20 ms: every read and every
# packet wakes processes on other vCPUs, and under WHPX each wakeup exits
# to QEMU. Unless the VM's audio_silence is send, nothing goes out while
# the VM plays nothing.
import ctypes
import ctypes.util
import importlib.abc
import importlib.machinery
import os
import queue
import re
import socket
import struct
import subprocess
import sys
import threading
import time
import zlib
from collections import deque
from concurrent.futures import ThreadPoolExecutor
from time import monotonic

os.environ.setdefault("XPRA_X264_PRESET", "ultrafast")
os.environ.setdefault("XPRA_B_FRAMES", "0")


def _repair_snap_fonts(
    mount_dir="/var/lib/snapd/mount",
    fonts_dir="/usr/share/fonts",
    home_dir=None,
    run_cmd=None,
    discard_ns_bin="/usr/lib/snapd/snap-discard-ns",
):
    """Reconnect desktop snaps whose fstab was generated before host font
    directories existed, so snapd bind-mounts /usr/share/fonts and
    /var/cache/fontconfig into the snap namespace."""
    import glob
    import shutil

    if not os.path.isdir(fonts_dir) or not os.path.isdir(mount_dir):
        return
    injected = run_cmd is not None
    if run_cmd is None:
        if not shutil.which("snap"):
            return

        def run_cmd(argv):
            return subprocess.run(
                argv,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                check=False,
            ).returncode

    if home_dir is None:
        home_dir = os.path.expanduser("~")
    prepared = False
    for user_fstab in sorted(glob.glob(os.path.join(mount_dir, "snap.*.user-fstab"))):
        base = os.path.basename(user_fstab)
        if not base.startswith("snap.") or not base.endswith(".user-fstab"):
            continue
        snap_name = base[len("snap.") : -len(".user-fstab")]
        if not re.fullmatch(r"[a-z0-9][a-z0-9_-]*", snap_name):
            continue
        try:
            with open(user_fstab, "r", encoding="utf-8", errors="ignore") as f:
                user_text = f.read()
        except OSError:
            continue
        if f"/doc/by-app/snap.{snap_name}" not in user_text:
            continue
        fstab = os.path.join(mount_dir, f"snap.{snap_name}.fstab")
        try:
            with open(fstab, "r", encoding="utf-8", errors="ignore") as f:
                fstab_text = f.read()
        except OSError:
            continue
        if (
            "/var/lib/snapd/hostfs/usr/share/fonts " in fstab_text
            and "/var/lib/snapd/hostfs/var/cache/fontconfig " in fstab_text
        ):
            continue
        if not prepared:
            prepared = True
            run_cmd([
                "sudo", "-n", "install", "-d", "-m", "0755",
                "/usr/share/fonts", "/usr/local/share/fonts", "/var/cache/fontconfig",
            ])
            if injected or shutil.which("fc-cache"):
                run_cmd(["sudo", "-n", "fc-cache", "-f"])
        run_cmd(["sudo", "-n", "snap", "disconnect", f"{snap_name}:desktop"])
        if os.path.exists(discard_ns_bin):
            run_cmd(["sudo", "-n", discard_ns_bin, snap_name])
        if run_cmd(["sudo", "-n", "snap", "connect", f"{snap_name}:desktop"]) == 0:
            run_cmd(["sudo", "-n", "rm", "-rf", f"/var/snap/{snap_name}/common/fontconfig"])
            for rel in (
                os.path.join("snap", snap_name, "common", ".cache", "fontconfig"),
                os.path.join("snap", snap_name, "current", ".cache", "fontconfig"),
                os.path.join("snap", snap_name, "current", ".config", "fontconfig", "fonts.conf"),
                os.path.join("snap", snap_name, "current", ".last_revision"),
            ):
                target = os.path.join(home_dir, rel)
                try:
                    if os.path.isdir(target) and not os.path.islink(target):
                        shutil.rmtree(target, ignore_errors=True)
                    elif os.path.exists(target) or os.path.islink(target):
                        os.unlink(target)
                except OSError:
                    pass


_OPEN_NOTIFY_BIN = """#!/usr/bin/python3 -S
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
"""

_XDG_OPEN_GUARD = """#!/bin/bash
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
"""

_EXO_OPEN_GUARD = """#!/bin/bash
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
"""

_GIO_GUARD = """#!/bin/bash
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
"""

_OPEN_NOTIFY_INSTALL_SCRIPT = (
    "set -eu\n"
    "install -d -m 0755 /usr/lib/pvm /usr/local/bin\n"
    "put() {\n"
    '  cat > "$2.new"\n'
    '  chmod "$1" "$2.new"\n'
    '  if cmp -s "$2.new" "$2"; then rm -f "$2.new"; else mv -f "$2.new" "$2"; fi\n'
    "}\n"
    "put 0755 /usr/lib/pvm/open-notify <<'PVM_EOF'\n" + _OPEN_NOTIFY_BIN + "PVM_EOF\n"
    "put 0755 /usr/lib/pvm/xdg-open-guard <<'PVM_EOF'\n" + _XDG_OPEN_GUARD + "PVM_EOF\n"
    "if [ -e /usr/bin/xdg-open.real ] || [ -e /usr/bin/xdg-open ]; then\n"
    "  if ! dpkg-divert --list /usr/bin/xdg-open | grep -q /usr/bin/xdg-open.real; then\n"
    "    dpkg-divert --local --quiet --rename --divert /usr/bin/xdg-open.real --add /usr/bin/xdg-open\n"
    "  fi\n"
    "  cmp -s /usr/lib/pvm/xdg-open-guard /usr/bin/xdg-open || install -m 0755 /usr/lib/pvm/xdg-open-guard /usr/bin/xdg-open\n"
    "fi\n"
    "if [ -x /usr/bin/exo-open ]; then\n"
    "  put 0755 /usr/local/bin/exo-open <<'PVM_EOF'\n" + _EXO_OPEN_GUARD + "PVM_EOF\n"
    "fi\n"
    "if [ -x /usr/bin/gio ]; then\n"
    "  put 0755 /usr/local/bin/gio <<'PVM_EOF'\n" + _GIO_GUARD + "PVM_EOF\n"
    "fi\n"
)


def _file_matches(path, expected):
    try:
        with open(path, "r", encoding="utf-8") as f:
            return f.read() == expected
    except OSError:
        return False


def _ensure_open_notify():
    """Idempotently install open-notify wrappers on existing VMs."""
    up_to_date = (
        _file_matches("/usr/lib/pvm/open-notify", _OPEN_NOTIFY_BIN)
        and _file_matches("/usr/lib/pvm/xdg-open-guard", _XDG_OPEN_GUARD)
    )
    if up_to_date and (os.path.exists("/usr/bin/xdg-open") or os.path.exists("/usr/bin/xdg-open.real")):
        up_to_date = (
            os.path.exists("/usr/bin/xdg-open.real")
            and _file_matches("/usr/bin/xdg-open", _XDG_OPEN_GUARD)
        )
    if up_to_date and os.path.exists("/usr/bin/exo-open") and os.access("/usr/bin/exo-open", os.X_OK):
        up_to_date = _file_matches("/usr/local/bin/exo-open", _EXO_OPEN_GUARD)
    if up_to_date and os.path.exists("/usr/bin/gio") and os.access("/usr/bin/gio", os.X_OK):
        up_to_date = _file_matches("/usr/local/bin/gio", _GIO_GUARD)
    if up_to_date:
        return
    try:
        subprocess.run(
            ["sudo", "-n", "bash", "-s"],
            input=_OPEN_NOTIFY_INSTALL_SCRIPT.encode("utf-8"),
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            check=False,
        )
    except OSError:
        pass


def _parse_startup_message(text):
    """Parse an X11 startup notification message into (action, startup_id)."""
    if not text:
        return None
    s = text.split("\x00", 1)[0].strip()
    colon = s.find(":")
    if colon <= 0:
        return None
    action = s[:colon].strip()
    if action not in ("new", "change", "remove"):
        return None
    rest = s[colon + 1:]
    i = 0
    n = len(rest)
    while i < n:
        while i < n and rest[i].isspace():
            i += 1
        if i >= n:
            break
        key_start = i
        while i < n and rest[i] != "=" and not rest[i].isspace():
            i += 1
        key = rest[key_start:i]
        if i >= n or rest[i] != "=":
            while i < n and not rest[i].isspace():
                i += 1
            continue
        i += 1  # skip '='
        chars = []
        if i < n and rest[i] == '"':
            i += 1
            while i < n and rest[i] != '"':
                if rest[i] == "\\" and i + 1 < n:
                    i += 1
                chars.append(rest[i])
                i += 1
            if i < n and rest[i] == '"':
                i += 1
        else:
            while i < n and not rest[i].isspace():
                if rest[i] == "\\" and i + 1 < n:
                    i += 1
                chars.append(rest[i])
                i += 1
        if key == "ID":
            sid = "".join(chars)
            return (action, sid) if sid else None
    return None


class _StartupMessageAssembler:
    """Reassembles 20-byte format-8 _NET_STARTUP_INFO chunks keyed by sender XID."""

    MAX_BYTES = 8192

    def __init__(self):
        self._bufs = {}

    def feed(self, sender_xid, data, begin=False):
        if isinstance(data, (list, tuple)):
            chunk = bytes(int(b) & 0xFF for b in data[:20])
        elif isinstance(data, (bytes, bytearray, memoryview)):
            chunk = bytes(data[:20])
        else:
            return None
        if begin:
            buf = bytearray(chunk)
            self._bufs[sender_xid] = buf
        else:
            buf = self._bufs.get(sender_xid)
            if buf is None:
                return None
            buf.extend(chunk)
        nul = buf.find(b"\x00")
        if nul >= 0:
            raw = bytes(buf[:nul])
            self._bufs.pop(sender_xid, None)
            return _parse_startup_message(raw.decode("utf-8", errors="replace"))
        if len(buf) > self.MAX_BYTES:
            self._bufs.pop(sender_xid, None)
        return None


class _StartupTracker:
    """Tracks pending app launches and drives busy cursor/window feedback."""

    MIN_SHOW_S = 0.25
    MAX_TIMEOUT_S = 8.0
    ORIGIN_ACTIVATE_GRACE_S = 0.45
    TITLE_CHANGE_MIN_AGE_S = 0.08

    def __init__(self, now_fn=monotonic, schedule_fn=None, cancel_fn=None, on_busy_changed=None):
        self._now = now_fn
        self._schedule = schedule_fn
        self._cancel = cancel_fn
        self._on_busy_changed = on_busy_changed
        self._pending = {}
        self._busy = False
        self._shown_at = 0.0
        self._hide_token = None

    @property
    def busy(self):
        return self._busy

    def _cancel_token(self, token):
        if token is not None and self._cancel is not None:
            self._cancel(token)

    def _set_busy(self, state):
        if self._busy == state:
            return
        self._busy = state
        if state:
            self._shown_at = self._now()
        if self._on_busy_changed is not None:
            self._on_busy_changed(state)

    def _maybe_schedule_hide(self):
        if self._pending or not self._busy:
            return
        remaining = self.MIN_SHOW_S - (self._now() - self._shown_at)
        if remaining > 0 and self._schedule is not None:
            if self._hide_token is None:
                self._hide_token = self._schedule(remaining, self._finish_hide)
            return
        self._cancel_token(self._hide_token)
        self._hide_token = None
        self._set_busy(False)

    def _finish_hide(self):
        self._hide_token = None
        if not self._pending and self._busy:
            self._set_busy(False)

    def start(self, sid, origin_wid=0, synthetic=False):
        if not sid:
            return
        now = self._now()
        if not synthetic:
            for old_sid in [s for s, e in self._pending.items() if e.get("synthetic")]:
                old_syn = self._pending.pop(old_sid, None)
                if old_syn is not None:
                    self._cancel_token(old_syn["timeout_token"])
        if self._hide_token is not None:
            self._cancel_token(self._hide_token)
            self._hide_token = None
        old = self._pending.pop(sid, None)
        if old is not None:
            self._cancel_token(old["timeout_token"])
        tok = None
        if self._schedule is not None:
            tok = self._schedule(self.MAX_TIMEOUT_S, lambda s=sid: self.remove(s))
        self._pending[sid] = {
            "started_at": now,
            "origin_wid": origin_wid or 0,
            "synthetic": bool(synthetic),
            "timeout_token": tok,
        }
        self._set_busy(True)

    def remove(self, sid, from_x11=False):
        entry = self._pending.pop(sid, None)
        if entry is None:
            return
        self._cancel_token(entry["timeout_token"])
        if from_x11 and not entry.get("synthetic"):
            for old_sid in [
                s for s, e in self._pending.items()
                if e.get("synthetic") and e["started_at"] <= entry["started_at"]
            ]:
                old = self._pending.pop(old_sid, None)
                if old is not None:
                    self._cancel_token(old["timeout_token"])
        if not self._pending:
            self._maybe_schedule_hide()

    def on_window_mapped(self, wid, startup_id="", is_or=False, is_tray=False):
        if is_or or is_tray or not self._pending:
            return
        for sid in list(self._pending.keys()):
            self.remove(sid)

    def on_window_activated(self, wid, is_or=False, is_tray=False):
        if is_or or is_tray or not self._pending:
            return
        now = self._now()
        to_remove = []
        for sid, entry in self._pending.items():
            if entry["origin_wid"] == wid and (now - entry["started_at"]) < self.ORIGIN_ACTIVATE_GRACE_S:
                continue
            to_remove.append(sid)
        for sid in to_remove:
            self.remove(sid)

    def on_window_title_changed(self, wid, is_or=False, is_tray=False):
        if is_or or is_tray or not self._pending:
            return
        now = self._now()
        to_remove = [
            sid for sid, entry in self._pending.items()
            if (now - entry["started_at"]) >= self.TITLE_CHANGE_MIN_AGE_S
            and not (entry["origin_wid"] and entry["origin_wid"] == wid)
        ]
        for sid in to_remove:
            self.remove(sid)


def _pvm_prep(runtime_dir):
    """Repair missing snap font bind mounts, install open-notify wrappers,
    merge Firefox touch-caret and software WebRender policies, and compile
    pvm-xinput.c and pvm-mesa-scope.c into ~/.cache/pvm/. Prints only the
    compiled pvm-xinput-<arch>.so path on stdout."""
    import json
    import platform
    import shutil

    _repair_snap_fonts()
    _ensure_open_notify()

    want_prefs = {
        "dom.w3c_touch_events.enabled": {"Value": 1, "Status": "default"},
        "layout.accessiblecaret.enabled_on_touch": {"Value": True, "Status": "default"},
        "layout.accessiblecaret.use_long_tap_injector": {"Value": True, "Status": "default"},
        "gfx.webrender.software": {"Value": True, "Status": "locked"},
    }
    for pdir in ("/etc/firefox/policies", "/etc/firefox-esr/policies"):
        if pdir == "/etc/firefox-esr/policies" and not os.path.isdir("/etc/firefox-esr") and not shutil.which("firefox-esr"):
            continue
        pfile = os.path.join(pdir, "policies.json")
        data = {}
        cur = None
        if os.path.exists(pfile):
            try:
                with open(pfile, "r", encoding="utf-8") as f:
                    cur = f.read()
                loaded = json.loads(cur)
                if isinstance(loaded, dict):
                    data = loaded
            except (OSError, ValueError):
                data = {}
        policies = data.get("policies")
        if not isinstance(policies, dict):
            policies = {}
        prefs = policies.get("Preferences")
        if not isinstance(prefs, dict):
            prefs = {}
        prefs.update(want_prefs)
        policies["Preferences"] = prefs
        data["policies"] = policies
        pol_body = json.dumps(data, indent=2) + "\n"
        if cur == pol_body:
            continue
        try:
            subprocess.run(["sudo", "-n", "mkdir", "-p", pdir], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
            res = subprocess.run(
                ["sudo", "-n", "tee", pfile],
                input=pol_body.encode("utf-8"),
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                check=False,
            )
            if res.returncode == 0:
                subprocess.run(["sudo", "-n", "chmod", "a+rX", pdir, pfile], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        except OSError:
            pass

    def _compile_cached(src_name, so_name, extra_flags):
        src_path = os.path.join(runtime_dir, src_name)
        if not (shutil.which("gcc") and os.path.isfile(src_path) and os.path.getsize(src_path) > 0):
            return ""
        cache_root = os.environ.get("XDG_CACHE_HOME") or os.path.join(os.path.expanduser("~"), ".cache")
        cdir = os.path.join(cache_root, "pvm")
        so_path = os.path.join(cdir, so_name)
        cached_src = os.path.join(cdir, src_name)
        try:
            with open(src_path, "rb") as f:
                want = f.read()
        except OSError:
            return ""
        need_build = not (os.path.isfile(so_path) and os.path.getsize(so_path) > 0)
        if not need_build:
            try:
                with open(cached_src, "rb") as f:
                    need_build = f.read() != want
            except OSError:
                need_build = True
        if need_build:
            try:
                os.makedirs(cdir, exist_ok=True)
                tmp = so_path + ".tmp"
                res = subprocess.run(
                    ["gcc", "-shared", "-fPIC", "-O2", src_path, "-o", tmp] + extra_flags,
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    check=False,
                )
                if res.returncode == 0:
                    os.replace(tmp, so_path)
                    with open(cached_src, "wb") as f:
                        f.write(want)
                elif os.path.exists(tmp):
                    os.unlink(tmp)
            except OSError:
                pass
        if os.path.isfile(so_path) and os.path.getsize(so_path) > 0:
            return so_path
        return ""

    arch = platform.machine()
    _compile_cached("pvm-mesa-scope.c", f"pvm-mesa-scope-{arch}.so", [])
    if shutil.which("Xtigervnc"):
        tso = _compile_cached("pvm-xinput.c", f"pvm-xinput-{arch}.so", ["-ldl", "-lpthread"])
        if tso:
            print(tso)


if len(sys.argv) >= 2 and sys.argv[1] == "--pvm-prep":
    _pvm_prep(sys.argv[2] if len(sys.argv) >= 3 else os.path.dirname(os.path.abspath(__file__)))
    sys.exit(0)

from xpra.platform import init, set_default_name

set_default_name("Xpra")
init()


def _audio_capture():
    from xpra.audio import gstreamer_util, src
    gstreamer_util.ENCODER_DEFAULT_OPTIONS.setdefault("opusenc", {})["frame-size"] = 60
    # read from PulseAudio every 50 ms instead of about 10: PulseAudio and
    # the capture threads woke a vCPU at every read, silence or not
    src.BUFFER_TIME, src.LATENCY_TIME = 200, 50
    try:
        # written by pvm whenever a client attaches
        with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "audio-silence")) as f:
            if f.read().strip() == "send":
                return
    except OSError:
        pass
    AudioSource = src.AudioSource
    setup = AudioSource.setup_pipeline_and_bus
    parse = AudioSource.do_parse_element_message

    def setup_pipeline_and_bus(self, elements):
        at = [n for n, e in enumerate(elements) if e.split(" ", 1)[0] in ("volume", "opusenc")]
        if at and any(e.startswith("opusenc") for e in elements):
            # cutter passes nothing after half a second below -70 dB, which
            # only digital silence is, and the 0.1 s before a sound with it.
            # It does not pass on what the encoder takes, so the source
            # would pick 44.1 kHz, which Opus refuses.
            elements = elements[:at[0]] + [
                'capsfilter caps="audio/x-raw,format=S16LE,rate=48000"',
                "cutter threshold-dB=-70 run-length=500000000 pre-length=100000000",
            ] + elements[at[0]:]
        return setup(self, elements)

    def do_parse_element_message(self, message, name, props=None):
        # Xpra drops the buffers around cutter's messages, which reach it
        # late: the start of a sound would be cut
        if name != "cutter":
            parse(self, message, name, props)

    AudioSource.setup_pipeline_and_bus = setup_pipeline_and_bus
    AudioSource.do_parse_element_message = do_parse_element_message


if "_audio_record" in sys.argv[1:]:
    _audio_capture()
if not (len(sys.argv) >= 2 and sys.argv[1] in ("start", "start-desktop")):
    from xpra.scripts.main import main
    sys.exit(main("xpra", ["xpra"] + sys.argv[1:]))

from xpra.os_util import gi_import  # noqa: E402
from xpra.x11.models import size_hints_util  # noqa: E402

GLib = gi_import("GLib")

# both sides at least this large is no limit
_NO_LIMIT = 8192
_sanitize_size_hints = size_hints_util.sanitize_size_hints


def sanitize_size_hints(size_hints):
    _sanitize_size_hints(size_hints)
    maxs = size_hints.get("maximum-size") if size_hints else None
    if maxs and maxs[0] >= _NO_LIMIT and maxs[1] >= _NO_LIMIT:
        del size_hints["maximum-size"]


# before the window model imports it by name
size_hints_util.sanitize_size_hints = sanitize_size_hints

from xpra.server.subsystem.keyboard import KeyboardServer  # noqa: E402

_text = queue.Queue()


def _typist():
    while True:
        s = _text.get()
        # an input method commits a word as one key event per character,
        # milliseconds apart: type it in one call
        while True:
            try:
                s += _text.get(timeout=0.03)
            except queue.Empty:
                break
        try:
            # XTEST delivers to the focused window; right after the Xpra
            # server starts, focus may not have settled yet.
            for _ in range(20):
                fg = subprocess.run(["xdotool", "getwindowfocus"], capture_output=True, timeout=5)
                if fg.returncode == 0 and fg.stdout.strip():
                    break
                time.sleep(0.05)
            keymap = subprocess.run(["xmodmap", "-pke"], capture_output=True, text=True, timeout=10).stdout
            if not re.search(r"^keycode 254 =\s*$", keymap, re.M):
                subprocess.run(["xmodmap", "-e", "keycode 254 ="], timeout=10, check=False)
                # applications reload the changed keymap asynchronously
                time.sleep(0.35)
            subprocess.run(["xdotool", "type", "--clearmodifiers", "--delay", "40", "--", s], timeout=60, check=False)
            # let applications look up the borrowed keysym before xdotool's
            # restore and our cleanup can race their XGetKeyboardMapping
            time.sleep(0.12)
            subprocess.run(["xmodmap", "-e", "keycode 254 ="], timeout=10, check=False)
        except Exception as e:  # keep typing later text
            print("pvm: xdotool type failed: %s" % e, file=sys.stderr)


threading.Thread(target=_typist, daemon=True).start()

# the server, once known, and the engine of the focused input context
_server = None
_focused = None
_caret = None
_caret_sent = {}
_ime_seq = 0
_ime_sent = {}
IBus = None
# the first the keymap holds is pressed
_NUDGE_KEYS = ("Control_R", "Control_L")
# the app takes a frame or more to move its cursor, longer when busy or
# when it switches views
_NUDGE_DELAYS = (50, 300, 1000)
# the keycode pressed and until when the engine eats it
_nudge = None
_nudge_gen = 0
_nudge_eaten = False
_nudge_pending_check = False
_touch_suppress_nudge = False


def _send_ime(bump=False):
    """Tells the client whether an editable ibus input context currently has
    focus on the focused window; bump increments the sequence after a tap so
    tapping an already-focused text field can re-open a dismissed touch
    keyboard."""
    global _ime_seq
    srv = _server
    if srv is None:
        return
    wid = getattr(srv, "_has_focus", 0)
    if not wid or wid not in srv._id_to_window:
        return
    if bump:
        _ime_seq += 1
    editable = bool(_focused is not None and getattr(_focused, "has_caret", False))
    state = (editable, _ime_seq)
    if _ime_sent.get(wid) == state:
        return
    _ime_sent[wid] = state
    for ss in list(srv._server_sources.values()):
        try:
            ss.send("window-metadata", wid, {"pvm-ime": state})
        except Exception as e:
            print("pvm: send ime focus: %s" % e, file=sys.stderr)


def _confirm_ime_after_click():
    global _nudge_pending_check
    if _nudge_pending_check and not _nudge_eaten and _focused is not None:
        _focused.has_caret = False
    _nudge_pending_check = False
    _send_ime(bump=True)
    return False


def _send_caret():
    """Sends where the focused app's text cursor is, relative to its
    window, once per change."""
    srv = _server
    if srv is None or _caret is None:
        return
    wid = getattr(srv, "_has_focus", 0)
    window = srv._id_to_window.get(wid) if wid else None
    if window is None:
        return
    try:
        gx, gy = window.get_property("geometry")[:2]
    except Exception:
        return
    x, y, w, h = _caret
    caret = (x - gx, y - gy, w, h)
    if _caret_sent.get(wid) == caret:
        return
    _caret_sent[wid] = caret
    for ss in list(srv._server_sources.values()):
        try:
            ss.send("window-metadata", wid, {"pvm-caret": caret})
        except Exception as e:
            print("pvm: send the text cursor: %s" % e, file=sys.stderr)


def _schedule_nudge():
    """Has the focused app tell where its text cursor is, once its cursor
    has moved; a later call replaces the earlier presses."""
    global _nudge_gen
    _nudge_gen += 1
    for ms in _NUDGE_DELAYS:
        GLib.timeout_add(ms, _press_nudge, _nudge_gen)


def _press_nudge(gen):
    global _nudge, _nudge_eaten, _nudge_pending_check
    srv = _server
    if _touch_suppress_nudge or gen != _nudge_gen or srv is None or _focused is None:
        return False
    from xpra.x11.bindings.keyboard import X11KeyboardBindings
    from xpra.x11.error import xlog
    keycode = 0
    with xlog:
        keyboard = X11KeyboardBindings()
        for name in _NUDGE_KEYS:
            keycodes = keyboard.get_keycodes(name)
            if keycodes:
                keycode = keycodes[0]
                break
    if keycode:
        _nudge = (keycode, monotonic() + 0.5)
        _nudge_eaten = False
        _nudge_pending_check = True
        srv.fake_key(keycode, True)
        srv.fake_key(keycode, False)
    return False


def _commit(s):
    """Commits s into the focused app through ibus; False when no app
    with ibus has the focus."""
    if _focused is None or IBus is None:
        return False
    try:
        _focused.commit_text(IBus.Text.new_from_string(s))
        return True
    except Exception as e:
        print("pvm: ibus commit failed: %s" % e, file=sys.stderr)
        return False


def _start_engine(tries=[0]):
    """Registers the engine once ibus-daemon, which Xpra starts after the
    display, takes connections; again after it restarts."""
    global IBus
    try:
        IBus = gi_import("IBus")
        GObject = gi_import("GObject")
    except Exception as e:
        print("pvm: no ibus bindings; input method text is typed with xdotool: %s" % e, file=sys.stderr)
        return False
    bus = IBus.Bus()
    if not bus.is_connected():
        tries[0] += 1
        if tries[0] > 120:
            print("pvm: ibus-daemon did not come up; input method text is typed with xdotool", file=sys.stderr)
            return False
        return True  # the timer tries again

    class PvmEngine(IBus.Engine):
        __gtype_name__ = "PvmEngine"

        def do_process_key_event(self, keyval, keycode, state):
            global _nudge_eaten
            # ibus counts keycodes from 8 lower than X
            if bool(_nudge) and keycode + 8 == _nudge[0] and monotonic() < _nudge[1]:
                _nudge_eaten = True
                return True
            return False

        def do_focus_in(self):
            global _focused, _caret
            _focused = self
            self.has_caret = False
            _send_ime()
            # the cursor it reported while another context had the focus
            if getattr(self, "caret", None):
                _caret = self.caret
                _send_caret()
            # a text field an app focused itself, such as after switching
            # views, is somewhere else; not for a focus the press gave, and
            # not while touch selection handles or menu dismissals are active
            if not _touch_suppress_nudge and not (_nudge and monotonic() < _nudge[1]):
                _schedule_nudge()

        def do_focus_out(self):
            global _focused
            self.has_caret = False
            if _focused is self:
                _focused = None
                _send_ime()

        def do_disable(self):
            self.has_caret = False
            if _focused is self:
                _send_ime()

        def do_set_cursor_location(self, x, y, w, h):
            global _caret
            if w < 0 or h <= 0:
                self.has_caret = False
                if _focused is self:
                    _send_ime()
                return
            self.has_caret = True
            self.caret = (x, y, w, h)
            if _focused is self:
                _caret = self.caret
                _send_caret()
                _send_ime()

    try:
        factory = IBus.Factory.new(bus.get_connection())
        factory.add_engine("pvm", GObject.type_from_name("PvmEngine"))
        component = IBus.Component(name="org.pvm.Engine", description="pvm", version="1", license="GPL",
                                   author="pvm", homepage="", command_line="", textdomain="")
        # layout "default" keeps the keymap the client set
        component.add_engine(IBus.EngineDesc(name="pvm", longname="pvm", description="host input method text",
                                             language="other", license="GPL", author="pvm", icon="", layout="default"))
        bus.register_component(component)

        def engine_set(b, res):
            try:
                b.set_global_engine_async_finish(res)
            except Exception as e:
                print("pvm: ibus engine failed; input method text is typed with xdotool: %s" % e, file=sys.stderr)

        # ibus-daemon asks this process for the engine before it answers,
        # so a blocking call would wait for itself
        bus.set_global_engine_async("pvm", -1, None, engine_set)
    except Exception as e:
        print("pvm: ibus engine failed; input method text is typed with xdotool: %s" % e, file=sys.stderr)
        return False

    def lost(_bus):
        global _focused
        _focused = None
        _send_ime()
        tries[0] = 0
        GLib.timeout_add(1000, _start_engine)

    bus.connect("disconnected", lost)
    # the objects live as long as the connection
    _start_engine.held = (bus, factory, component, PvmEngine)
    print("pvm: ibus engine ready", file=sys.stderr)
    return False


GLib.timeout_add(1000, _start_engine)

_init = KeyboardServer.__init__


def __init__(self, *args, **kwargs):
    global _server
    _server = self
    _init(self, *args, **kwargs)


KeyboardServer.__init__ = __init__

from xpra.server.subsystem.pointer import PointerServer  # noqa: E402

_button_action = PointerServer.do_process_button_action
_process_mouse_common = PointerServer.process_mouse_common

import math  # noqa: E402

_touch_sock = os.environ.pop("PVM_TOUCH_SOCK", "")
_touch_dgram = None
_active_touch_ids = set()
_dismiss_touch_ids = set()
_longpress_touch_ids = set()
_hold_timers = {}
_touch_reset_gen = 0
_longpress_pending_end = {}
_menu_touches = {}
_menu_coast_timer = 0
_menu_coast_state = None
_last_touch_at = 0.0
_in_button_action = False
_NON_MENU_OR_TYPES = frozenset(("TOOLTIP", "NOTIFICATION", "SPLASH", "DND"))
_SCROLLABLE_OR_MENU_MIN_W = 80
_SCROLLABLE_OR_MENU_MIN_H = 180
_NATIVE_TOUCH_LONGPRESS_CLASSES = ("firefox", "chromium", "google-chrome", "microsoft-edge")
_SCROLL_UNITS_PER_PX = 120.0 / 56.0
_LONGPRESS_HOLD_MS = 550
_MENU_COAST_INTERVAL_MS = 16
_MENU_COAST_TAU_S = 0.30
_MENU_FLICK_MIN_VEL = 220.0
_MENU_FLICK_STOP_VEL = 35.0
_MENU_FLICK_PAUSE_RESET_S = 0.065
_xtest_lib = []


def _xtest():
    if not _xtest_lib:
        try:
            lib = ctypes.CDLL(ctypes.util.find_library("Xtst") or "libXtst.so.6")
            lib.XTestFakeMotionEvent.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_ulong]
            lib.XTestFakeButtonEvent.argtypes = [ctypes.c_void_p, ctypes.c_uint, ctypes.c_int, ctypes.c_ulong]
            _xtest_lib.append(lib)
        except Exception:
            _xtest_lib.append(None)
    return _xtest_lib[0]


def _xtest_warp(ax, ay):
    lib = _xtest()
    if lib is None:
        return False
    try:
        mons = _monitors()
        lib.XTestFakeMotionEvent(mons.display, -1, int(round(ax)), int(round(ay)), 0)
        mons.x11.XFlush(mons.display)
        return True
    except Exception:
        return False


def _xtest_right_click(ax, ay):
    lib = _xtest()
    if lib is None:
        return False
    try:
        mons = _monitors()
        lib.XTestFakeMotionEvent(mons.display, -1, int(round(ax)), int(round(ay)), 0)
        lib.XTestFakeButtonEvent(mons.display, 3, 1, 0)
        lib.XTestFakeButtonEvent(mons.display, 3, 0, 0)
        mons.x11.XFlush(mons.display)
        return True
    except Exception:
        return False


def _window_has_native_touch_longpress(win):
    if win is None:
        return False
    cached = getattr(win, "_pvm_native_lp", None)
    if cached is not None:
        return cached
    native_lp = False
    try:
        cinst = win.get_property("class-instance") or ()
        joined = " ".join(str(x).lower() for x in cinst)
        if any(tok in joined for tok in _NATIVE_TOUCH_LONGPRESS_CLASSES):
            native_lp = True
    except Exception:
        pass
    if not native_lp:
        try:
            pid = int(win.get_property("pid") or 0)
            if pid > 0:
                exe = os.readlink(f"/proc/{pid}/exe")
                if os.path.exists(os.path.join(os.path.dirname(exe), "v8_context_snapshot.bin")):
                    native_lp = True
        except Exception:
            pass
    try:
        win._pvm_native_lp = native_lp
    except Exception:
        pass
    return native_lp


def _cancel_hold_timer(touch_id):
    tid = _hold_timers.pop(touch_id, 0)
    if tid:
        try:
            GLib.source_remove(tid)
        except Exception:
            pass


def _cancel_all_hold_timers():
    for touch_id in list(_hold_timers.keys()):
        _cancel_hold_timer(touch_id)


def _cancel_menu_coast():
    global _menu_coast_timer, _menu_coast_state
    was = bool(_menu_coast_timer)
    if _menu_coast_timer:
        tid, _menu_coast_timer = _menu_coast_timer, 0
        try:
            GLib.source_remove(tid)
        except Exception:
            pass
    _menu_coast_state = None
    return was


def _tick_menu_coast():
    global _menu_coast_timer, _menu_coast_state
    st = _menu_coast_state
    if not _menu_coast_timer or st is None:
        _menu_coast_timer = 0
        _menu_coast_state = None
        return False
    menu_xid, vx, vy, last_t = st
    try:
        from xpra.x11.bindings.window import X11WindowBindings
        from xpra.x11.error import xswallow
        mapped = False
        with xswallow:
            mapped = bool(X11WindowBindings().is_mapped(menu_xid))
        if not mapped:
            _menu_coast_timer = 0
            _menu_coast_state = None
            return False
    except Exception:
        _menu_coast_timer = 0
        _menu_coast_state = None
        return False
    now = monotonic()
    dt = max(0.0, min(0.05, now - last_t))
    if dt <= 0.0:
        return True
    decay = math.exp(-dt / _MENU_COAST_TAU_S)
    vx *= decay
    vy *= decay
    if math.hypot(vx, vy) < _MENU_FLICK_STOP_VEL:
        _menu_coast_timer = 0
        _menu_coast_state = None
        return False
    _send_touch_dgram(5, 0, -vx * dt * _SCROLL_UNITS_PER_PX, -vy * dt * _SCROLL_UNITS_PER_PX)
    st[1] = vx
    st[2] = vy
    st[3] = now
    return True


def _find_open_or_menu_at(srv, ax, ay):
    try:
        from xpra.x11.bindings.window import X11WindowBindings
        from xpra.x11.error import xswallow
    except Exception:
        return 0
    found = 0
    with xswallow:
        x11w = X11WindowBindings()
        for w in list(getattr(srv, "_id_to_window", {}).values()):
            if w is None or not hasattr(w, "is_OR") or not w.is_OR():
                continue
            if getattr(w, "_pvm_pass_input", False) or _is_input_passthrough(w):
                continue
            wtypes = set(w.get_property("window-type") or ())
            if wtypes & _NON_MENU_OR_TYPES:
                continue
            xid = int(getattr(w, "xid", 0) or 0)
            if not xid or not x11w.is_mapped(xid):
                continue
            geom = w.get_property("geometry")
            if not geom or len(geom) < 4:
                continue
            gx, gy, gw, gh = int(geom[0]), int(geom[1]), int(geom[2]), int(geom[3])
            if gw < _SCROLLABLE_OR_MENU_MIN_W or gh < _SCROLLABLE_OR_MENU_MIN_H:
                continue
            if gx <= ax < gx + gw and gy <= ay < gy + gh:
                found = xid
    return found


def _mapped_or_menu_xids(srv):
    try:
        from xpra.x11.bindings.window import X11WindowBindings
        from xpra.x11.error import xswallow
    except Exception:
        return frozenset()
    res = set()
    with xswallow:
        x11w = X11WindowBindings()
        for w in list(getattr(srv, "_id_to_window", {}).values()):
            if w is None or not hasattr(w, "is_OR") or not w.is_OR():
                continue
            if getattr(w, "_pvm_pass_input", False) or _is_input_passthrough(w):
                continue
            wtypes = set(w.get_property("window-type") or ())
            if wtypes & _NON_MENU_OR_TYPES:
                continue
            xid = int(getattr(w, "xid", 0) or 0)
            if not xid or not x11w.is_mapped(xid):
                continue
            geom = w.get_property("geometry")
            if not geom or len(geom) < 4 or int(geom[2]) <= 1 or int(geom[3]) <= 1:
                continue
            res.add(xid)
    return frozenset(res)


def _flush_longpress_pending_end():
    if not _longpress_pending_end:
        return
    items = list(_longpress_pending_end.items())
    _longpress_pending_end.clear()
    for tid, (nx, ny) in items:
        if tid not in _active_touch_ids:
            _send_touch_dgram(3, tid, nx, ny)


def _on_touch_longpress(srv, touch_id, ax, ay, nx, ny):
    _hold_timers.pop(touch_id, None)
    if touch_id not in _active_touch_ids or len(_active_touch_ids) != 1:
        return False
    _active_touch_ids.discard(touch_id)
    _longpress_touch_ids.add(touch_id)
    gen = _touch_reset_gen
    before_menus = _mapped_or_menu_xids(srv)
    _longpress_pending_end[touch_id] = (nx, ny)
    # Emit right-click before ending the touch so multi-selection widgets
    # (e.g. Thunar's ExoIconView) open the context menu for the full selection
    # instead of collapsing it on emulated ButtonRelease(1). If no menu opens
    # while the touch is active (e.g. GtkTextView in gedit), end the touch and
    # retry the right-click once (re-checking before retrying so a slow menu
    # is never dismissed).
    _xtest_right_click(ax, ay)

    def _retry():
        if _touch_reset_gen != gen:
            return False
        if not (_mapped_or_menu_xids(srv) - before_menus):
            _xtest_right_click(ax, ay)
        return False

    def _finish():
        pending = _longpress_pending_end.pop(touch_id, None)
        if _touch_reset_gen != gen:
            return False
        if pending is not None and touch_id not in _active_touch_ids:
            _send_touch_dgram(3, touch_id, pending[0], pending[1])
        if not (_mapped_or_menu_xids(srv) - before_menus):
            GLib.timeout_add(40, _retry)
        return False

    GLib.timeout_add(50, _finish)
    return False


class _XCrossingEvent(ctypes.Structure):
    _fields_ = [
        ("type", ctypes.c_int), ("serial", ctypes.c_ulong),
        ("send_event", ctypes.c_int), ("display", ctypes.c_void_p),
        ("window", ctypes.c_ulong), ("root", ctypes.c_ulong),
        ("subwindow", ctypes.c_ulong), ("time", ctypes.c_ulong),
        ("x", ctypes.c_int), ("y", ctypes.c_int),
        ("x_root", ctypes.c_int), ("y_root", ctypes.c_int),
        ("mode", ctypes.c_int), ("detail", ctypes.c_int),
        ("same_screen", ctypes.c_int), ("focus", ctypes.c_int),
        ("state", ctypes.c_uint),
    ]


class _XEventPad(ctypes.Union):
    _fields_ = [("xcrossing", _XCrossingEvent), ("pad", ctypes.c_long * 24)]


def _try_dismiss_open_or_menus(srv, ax, ay):
    """When an override_redirect popup menu (such as Electron's MenuHost
    context menu) is open and a finger touches outside it, dismiss only that
    menu via synthetic NotifyGrab/NotifyUngrab so any underlying touch
    selection handles and floating quick menu remain intact."""
    try:
        from xpra.x11.bindings.window import X11WindowBindings
        from xpra.x11.error import xswallow
    except Exception:
        return False
    candidates = []
    with xswallow:
        x11w = X11WindowBindings()
        for w in list(getattr(srv, "_id_to_window", {}).values()):
            if w is None or not hasattr(w, "is_OR") or not w.is_OR():
                continue
            if getattr(w, "_pvm_pass_input", False) or _is_input_passthrough(w):
                continue
            wtypes = set(w.get_property("window-type") or ())
            if wtypes & _NON_MENU_OR_TYPES:
                continue
            xid = int(getattr(w, "xid", 0) or 0)
            if not xid or not x11w.is_mapped(xid):
                continue
            geom = w.get_property("geometry")
            if not geom or len(geom) < 4:
                continue
            gx, gy, gw, gh = int(geom[0]), int(geom[1]), int(geom[2]), int(geom[3])
            if gw <= 1 or gh <= 1:
                continue
            if gx <= ax < gx + gw and gy <= ay < gy + gh:
                return False
            candidates.append(xid)
    if not candidates:
        return False
    try:
        mons = _monitors()
        for xid in candidates:
            for ev_type, mode in ((7, 1), (8, 2)):
                ev = _XEventPad()
                ev.xcrossing.type = ev_type
                ev.xcrossing.window = xid
                ev.xcrossing.root = mons.root
                ev.xcrossing.mode = mode
                ev.xcrossing.detail = 0
                ev.xcrossing.same_screen = 1
                ev.xcrossing.focus = 1
                mons.x11.XSendEvent(mons.display, xid, 0, 0, ctypes.byref(ev))
        mons.x11.XFlush(mons.display)
    except Exception:
        return False
    for _ in range(6):
        time.sleep(0.005)
        with xswallow:
            x11w = X11WindowBindings()
            if any(not x11w.is_mapped(xid) for xid in candidates):
                return True
    return False


def do_process_button_action(self, proto, device_id, wid, button, pressed, pointer, props):
    global _in_button_action, _last_touch_at, _touch_suppress_nudge
    if pressed and button in (1, 2, 3):
        _last_touch_at = 0.0
        _touch_suppress_nudge = False
    _in_button_action = True
    try:
        r = _button_action(self, proto, device_id, wid, button, pressed, pointer, props)
    finally:
        _in_button_action = False
    # a click into text moves the cursor
    if button == 1 and not pressed:
        _touch_suppress_nudge = False
        _schedule_nudge()
        GLib.timeout_add(110, _confirm_ime_after_click)
    return r


def process_mouse_common(self, proto, device_id, wid, opointer, props=None):
    # Suppress touch-induced XTestFakeMotionEvent during active touch or
    # shortly afterward; Chromium hides touch selection handles on kMouseMoved.
    if (not _in_button_action and _touch_sock
            and (_active_touch_ids or (_last_touch_at and (monotonic() - _last_touch_at) < 0.45))):
        return None
    return _process_mouse_common(self, proto, device_id, wid, opointer, props)


PointerServer.do_process_button_action = do_process_button_action
PointerServer.process_mouse_common = process_mouse_common


def _send_touch_dgram(op, touch_id, nx, ny):
    global _touch_dgram
    if not _touch_sock:
        return
    try:
        if _touch_dgram is None:
            _touch_dgram = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
        _touch_dgram.sendto(
            struct.pack("=BBHIdd", op & 0xFF, 0, 0, touch_id & 0xFFFFFFFF, float(nx), float(ny)),
            _touch_sock,
        )
    except OSError:
        pass


def _process_pvm_touch(self, proto, packet):
    global _last_touch_at, _nudge_gen, _touch_suppress_nudge, _menu_coast_timer, _menu_coast_state, _touch_reset_gen
    if self.readonly or not _touch_sock:
        return
    ss = self.get_server_source(proto)
    if ss is not None and hasattr(ss, "emit"):
        try:
            ss.emit("user-event", "pvm-touch")
            if getattr(ss, "uuid", None):
                self.last_mouse_user = ss.uuid
            self.set_ui_driver(ss)
        except Exception:
            pass
    try:
        op = int(packet[1])
        touch_id = int(packet[2])
        wid = int(packet[3])
        sx_100 = int(packet[4])
        sy_100 = int(packet[5])
        is_tap = bool(packet[6]) if len(packet) > 6 else False
    except (IndexError, TypeError, ValueError):
        return
    if op == 4:
        _touch_reset_gen += 1
        _cancel_all_hold_timers()
        _cancel_menu_coast()
        _active_touch_ids.clear()
        _dismiss_touch_ids.clear()
        _longpress_touch_ids.clear()
        _longpress_pending_end.clear()
        _menu_touches.clear()
        _last_touch_at = monotonic()
        _send_touch_dgram(4, 0, 0.0, 0.0)
        return
    _last_touch_at = monotonic()
    if touch_id in _dismiss_touch_ids:
        if op == 3:
            _dismiss_touch_ids.discard(touch_id)
            _active_touch_ids.discard(touch_id)
        return
    if touch_id in _longpress_touch_ids:
        if op == 3:
            _longpress_touch_ids.discard(touch_id)
            _active_touch_ids.discard(touch_id)
        return
    rx = sx_100 / 100.0
    ry = sy_100 / 100.0
    try:
        adj = self._adjust_pointer(proto, 0, wid, [rx, ry])
        ax, ay = float(adj[0]), float(adj[1])
    except Exception:
        ax, ay = rx, ry
    try:
        sw, sh = self.get_display_size()
    except Exception:
        return
    nx = min(max(ax / max(1.0, float(sw)), 0.0), 0.99999)
    ny = min(max(ay / max(1.0, float(sh)), 0.0), 0.99999)

    if touch_id in _menu_touches:
        st = _menu_touches[touch_id]
        if op == 2:
            now = monotonic()
            if not st[6]:
                st[6] = True
                _xtest_warp(st[1], st[2])
            dx = ax - st[3]
            dy = ay - st[4]
            dt = max(0.001, min(0.1, now - st[5]))
            inst_vx = dx / dt
            inst_vy = dy / dt
            if st[7] == 0.0 and st[8] == 0.0:
                st[7], st[8] = inst_vx, inst_vy
            else:
                st[7] = 0.6 * st[7] + 0.4 * inst_vx
                st[8] = 0.6 * st[8] + 0.4 * inst_vy
            st[3], st[4], st[5] = ax, ay, now
            _send_touch_dgram(5, 0, -dx * _SCROLL_UNITS_PER_PX, -dy * _SCROLL_UNITS_PER_PX)
            return
        if op == 3:
            _menu_touches.pop(touch_id, None)
            _active_touch_ids.discard(touch_id)
            if st[6]:
                now = monotonic()
                if (now - st[5]) <= _MENU_FLICK_PAUSE_RESET_S and math.hypot(st[7], st[8]) >= _MENU_FLICK_MIN_VEL:
                    _cancel_menu_coast()
                    _menu_coast_state = [st[0], st[7], st[8], now]
                    _menu_coast_timer = GLib.timeout_add(_MENU_COAST_INTERVAL_MS, _tick_menu_coast)
            elif not st[9]:
                nx0 = min(max(st[1] / max(1.0, float(sw)), 0.0), 0.99999)
                ny0 = min(max(st[2] / max(1.0, float(sh)), 0.0), 0.99999)
                _send_touch_dgram(1, touch_id, nx0, ny0)
                GLib.timeout_add(18, lambda: (_send_touch_dgram(3, touch_id, nx0, ny0), False)[1])
            return

    if op == 1:
        _touch_reset_gen += 1
        _flush_longpress_pending_end()
        _active_touch_ids.add(touch_id)
        if len(_active_touch_ids) > 1:
            _cancel_all_hold_timers()
        # Cancel pending Control_R nudge timers and suppress focus-in nudges
        # while touch gestures or selection handles are active; Chromium hides
        # touch selection handles on kKeyPressed.
        _touch_suppress_nudge = True
        _nudge_gen += 1
        menu_xid = _find_open_or_menu_at(self, ax, ay)
        if menu_xid:
            _cancel_all_hold_timers()
            was_coasting = _cancel_menu_coast()
            _menu_touches[touch_id] = [menu_xid, ax, ay, ax, ay, monotonic(), False, 0.0, 0.0, was_coasting]
            return
        if _try_dismiss_open_or_menus(self, ax, ay):
            _dismiss_touch_ids.add(touch_id)
            return
        win = None
        if wid:
            win = self.get_window(wid) if hasattr(self, "get_window") else getattr(self, "_id_to_window", {}).get(wid)
            if win is not None and hasattr(win, "is_OR") and not win.is_OR():
                if getattr(self, "_has_focus", 0) != wid:
                    try:
                        self._focus(ss, wid, None)
                    except Exception:
                        pass
        if (len(_active_touch_ids) == 1 and win is not None
                and hasattr(win, "is_OR") and not win.is_OR()
                and not _window_has_native_touch_longpress(win)):
            _cancel_hold_timer(touch_id)
            _hold_timers[touch_id] = GLib.timeout_add(
                _LONGPRESS_HOLD_MS, _on_touch_longpress, self, touch_id, ax, ay, nx, ny
            )
    elif op == 2:
        _cancel_hold_timer(touch_id)
        _active_touch_ids.add(touch_id)
    elif op == 3:
        _cancel_hold_timer(touch_id)
        _active_touch_ids.discard(touch_id)

    _send_touch_dgram(op, touch_id, nx, ny)
    if op == 3 and is_tap:
        _touch_suppress_nudge = False
        if _focused is not None:
            _schedule_nudge()
        GLib.timeout_add(110, _confirm_ime_after_click)


PointerServer._process_pvm_touch = _process_pvm_touch
_init_pointer_handlers = PointerServer.init_packet_handlers


def init_packet_handlers(self):
    _init_pointer_handlers(self)
    self.add_packet_handler("pvm-touch", self._process_pvm_touch, True)


PointerServer.init_packet_handlers = init_packet_handlers


def _patch_server_base(mod):
    ServerBase = mod.ServerBase
    _make_hello = ServerBase.make_hello
    _add_new_client = getattr(ServerBase, "add_new_client", None)
    _send_initial_data = getattr(ServerBase, "send_initial_data", None)
    _cleanup_protocol = ServerBase.cleanup_protocol

    def make_hello(self, source):
        caps = _make_hello(self, source)
        caps["pvm.touch"] = bool(_touch_sock and os.path.exists(_touch_sock))
        return caps

    def add_new_client(self, ss, c, *args, **kwargs):
        busy_cap = False
        try:
            if hasattr(c, "boolget"):
                busy_cap = bool(c.boolget("pvm.busy", False))
            elif isinstance(c, dict):
                busy_cap = bool(c.get("pvm.busy", False))
        except Exception:
            busy_cap = False
        ss._pvm_busy_cap = busy_cap
        return _add_new_client(self, ss, c, *args, **kwargs)

    def send_initial_data(self, ss):
        res = _send_initial_data(self, ss)
        if getattr(ss, "_pvm_busy_cap", False):
            _send_progress_cursor(ss)
            if _startup_tracker is not None and _startup_tracker.busy:
                try:
                    ss.send("pvm-busy", True)
                except Exception as e:
                    print("pvm: send initial busy: %s" % e, file=sys.stderr)
        return res

    def cleanup_protocol(self, protocol):
        global _touch_reset_gen
        if _touch_sock:
            _touch_reset_gen += 1
            _cancel_all_hold_timers()
            _cancel_menu_coast()
            _active_touch_ids.clear()
            _dismiss_touch_ids.clear()
            _longpress_touch_ids.clear()
            _longpress_pending_end.clear()
            _menu_touches.clear()
            _send_touch_dgram(4, 0, 0.0, 0.0)
        return _cleanup_protocol(self, protocol)

    ServerBase.make_hello = make_hello
    if callable(_add_new_client):
        ServerBase.add_new_client = add_new_client
    if callable(_send_initial_data):
        ServerBase.send_initial_data = send_initial_data
    ServerBase.cleanup_protocol = cleanup_protocol
_get_keycode = KeyboardServer.get_keycode


def get_keycode(self, ss, client_keycode, keyname, pressed, modifiers, keyval, keystr, group):
    global _server, _touch_suppress_nudge
    _server = self
    if pressed:
        _touch_suppress_nudge = False
    text = client_keycode == 0 and bool(keystr) and keystr.isprintable()
    if text and keyname.startswith("U+"):
        keycode, rgroup = -1, group
    else:
        keycode, rgroup = _get_keycode(self, ss, client_keycode, keyname, pressed, modifiers, keyval, keystr, group)
    if keycode < 0 and pressed and text:
        if _commit(keystr):
            _schedule_nudge()
        else:
            _text.put(keystr)
    return keycode, rgroup


KeyboardServer.get_keycode = get_keycode

from xpra.server.window.compress import WindowSource  # noqa: E402

# tiny updates go straight to lossless rgb; larger updates always pass
# through Xpra's auto-encoding selector first so scroll and video detection run
_SMALL_LOSSLESS_PIXELS = 65_536
_LOSSLESS_PIXELS = _SMALL_LOSSLESS_PIXELS
# a click repaints up to a whole message, about 1.1 megapixels in a
# maximized Claude Desktop; whole-window repaints stay lossy
_QUIET_LOSSLESS_PIXELS = 1200 * 1000
_QUIET_SECONDS = 0.3
# a larger update goes out as rgb when lz4 shrinks its pixels to this
# share of their 4 bytes: text at a quarter or less, photos at 0.7 and more
_RGB_GOOD_RATIO = 0.25
# a judgement holds this long, as sampling costs a few milliseconds in a
# busy VM; an update that went out as rgb is judged by its real size
_RGB_JUDGED_SECONDS = 0.5
_PRESERVED_AUTO_ENCODINGS = frozenset(("scroll", "h264", "vp8", "vp9", "av1"))
_MAX_UNFOCUSED_BATCH_DELAY_MS = 40
_MAX_BATCH_CAP_QUEUE_SIZE = 4


class _PerWindowSerialExecutor:
    """Runs callables strictly sequentially in FIFO order per key while
    distinct keys execute concurrently across a bounded daemon-style pool."""

    def __init__(self, max_workers=None):
        if max_workers is None:
            max_workers = min(4, max(2, os.cpu_count() or 2))
        self._max_workers = max(1, int(max_workers))
        self._pool = ThreadPoolExecutor(
            max_workers=self._max_workers,
            thread_name_prefix="pvm-enc",
        )
        self._lock = threading.Lock()
        self._queues = {}
        self._running = set()
        self._closed = set()

    def submit(self, key, fn):
        with self._lock:
            if key in self._closed:
                return False
            q = self._queues.get(key)
            if q is None:
                q = deque()
                self._queues[key] = q
            q.append(fn)
            if key in self._running:
                return True
            self._running.add(key)
        self._pool.submit(self._drain, key)
        return True

    def _drain(self, key):
        while True:
            with self._lock:
                q = self._queues.get(key)
                if not q or key in self._closed:
                    self._running.discard(key)
                    self._queues.pop(key, None)
                    if key not in self._queues:
                        self._closed.discard(key)
                    return
                fn = q.popleft()
            try:
                fn()
            except Exception as e:
                print(f"pvm: encode worker error: {e}", file=sys.stderr)

    def qsize(self, key):
        with self._lock:
            q = self._queues.get(key)
            return len(q) if q is not None else 0

    def cancel_key(self, key):
        with self._lock:
            q = self._queues.pop(key, None)
            if q is not None:
                q.clear()
            if key in self._running:
                self._closed.add(key)

    def shutdown(self, wait=True):
        self._pool.shutdown(wait=wait)


def _cap_batch_delay(batch, window=None, damage_packet_queue_size=0,
                     max_delay=_MAX_UNFOCUSED_BATCH_DELAY_MS,
                     max_queue=_MAX_BATCH_CAP_QUEUE_SIZE):
    """Clamp batch.delay to max_delay for visible, non-minimized, unlocked
    windows when the outgoing damage packet queue is not congested."""
    if batch is None or getattr(batch, "locked", False):
        return getattr(batch, "delay", 0)
    if window is not None:
        if getattr(window, "is_minimized", False) or getattr(window, "iconic", False):
            return batch.delay
        if hasattr(window, "get_property"):
            try:
                if window.get_property("iconic"):
                    return batch.delay
            except Exception:
                pass
    if damage_packet_queue_size > max_queue:
        return batch.delay
    if batch.delay > max_delay:
        batch.delay = max_delay
    return batch.delay


def _normalize_video_pixel_format(ws, image):
    fmt = image.get_pixel_format()
    if not fmt or "A" not in fmt:
        return "ok"
    opaque_normal = (
        "NORMAL" in getattr(ws, "window_type", ())
        and not getattr(ws, "is_OR", False)
        and not getattr(ws, "has_shape", False)
        and image.get_width() >= 200
        and image.get_height() >= 200
    )
    if not opaque_normal:
        return "fallback"
    new_fmt = fmt.replace("A", "X")
    image.set_pixel_format(new_fmt)
    if getattr(ws, "pixel_format", "") == fmt:
        ws.pixel_format = new_fmt
    return "ok"


def _pvm_select_auto_encoding(self, orig_fn, w, h, options, current_encoding,
                              encoding_options, now_fn=monotonic):
    n = w * h
    now = now_fn()
    hist = getattr(self, "_pvm_px_hist", None)
    if hist is None:
        hist = []
    hist = [item for item in hist if now - item[0] < _QUIET_SECONDS]
    hist.append((now, n))
    self._pvm_px_hist = hist
    hist_recent = sum(px for _t, px in hist)

    stat_events = getattr(getattr(self, "statistics", None), "last_damage_events", ())
    stat_recent = sum(
        ew * eh for when, _x, _y, ew, eh in tuple(stat_events)
        if now - when < _QUIET_SECONDS
    )
    recent = max(hist_recent, stat_recent)

    has_alpha = (
        getattr(self, "image_depth", 24) > 24
        and getattr(self, "client_bit_depth", 24) > 24
    )
    rgb = None
    if has_alpha and "rgb32" in encoding_options:
        rgb = "rgb32"
    elif "rgb24" in encoding_options:
        rgb = "rgb24"

    eligible = not getattr(self, "has_shape", False) and getattr(self, "encoding", "") != "grayscale"
    if eligible and n <= _SMALL_LOSSLESS_PIXELS and rgb is not None:
        return rgb

    coding = orig_fn(self, w, h, options, current_encoding, encoding_options)
    if coding in _PRESERVED_AUTO_ENCODINGS or coding not in ("jpeg", "webp"):
        return coding

    if (eligible and not getattr(self, "is_OR", False)
            and n <= _QUIET_LOSSLESS_PIXELS and rgb is not None and recent <= 2 * n):
        return rgb
    return coding


_pvm_enc_executor = None


def _install_sharp_encoding_policy():
    _update_encoding_options = WindowSource.update_encoding_options
    _do_get_auto_encoding = WindowSource.do_get_auto_encoding

    def update_encoding_options(self, force_reload=False):
        _update_encoding_options(self, force_reload)
        self._rgb_auto_threshold = max(self._rgb_auto_threshold, _SMALL_LOSSLESS_PIXELS)

    WindowSource.update_encoding_options = update_encoding_options

    def do_get_auto_encoding(self, w, h, options, current_encoding, encoding_options):
        return _pvm_select_auto_encoding(
            self, _do_get_auto_encoding, w, h, options, current_encoding, encoding_options
        )

    WindowSource.do_get_auto_encoding = do_get_auto_encoding

    try:
        from xpra.server.window.video_compress import WindowVideoSource
        # Xpra 6.5's inverted AV_SYNC_DEFAULT check delays video_subregion frames
        # in encode_queue while non-video updates paint immediately, causing both
        # ~200-300 ms latency and out-of-order snap-back. Keep frame encode delay
        # at 0 even if an older client connects without --av-sync=no.
        _orig_get_frame_encode_delay = getattr(WindowVideoSource, "get_frame_encode_delay", None)
        if callable(_orig_get_frame_encode_delay) and not getattr(_orig_get_frame_encode_delay, "_pvm_no_av_delay", False):
            def get_frame_encode_delay(self, options):
                return 0

            get_frame_encode_delay._pvm_no_av_delay = True
            WindowVideoSource.get_frame_encode_delay = get_frame_encode_delay

        # Xpra 6.5's encode_scrolling calls queue_damage_packet with 3 args
        # (omitting options), which raises TypeError when scroll is supported.
        # Pass a typedict because do_schedule_auto_refresh calls options.boolget().
        _orig_qdp = getattr(WindowVideoSource, "queue_damage_packet", None)
        if callable(_orig_qdp) and not getattr(_orig_qdp, "_pvm_opt_default", False):
            try:
                from xpra.util.objects import typedict as _opt_dict
            except Exception:
                class _opt_dict(dict):
                    def boolget(self, key, default=False):
                        return bool(self.get(key, default))

            def queue_damage_packet(self, packet, damage_time, process_damage_time, options=None):
                return _orig_qdp(self, packet, damage_time, process_damage_time,
                                 _opt_dict() if options is None else options)

            queue_damage_packet._pvm_opt_default = True
            WindowVideoSource.queue_damage_packet = queue_damage_packet

        # Avoid stalling non-video regions (sidebar, scrollbar, selection edges)
        # behind video_subregion by 50-150ms during scrolling/streaming updates.
        try:
            from xpra.server.window.video_subregion import VideoSubregion
            _orig_vs_init_vars = getattr(VideoSubregion, "init_vars", None)
            if callable(_orig_vs_init_vars) and not getattr(_orig_vs_init_vars, "_pvm_no_wait", False):
                def init_vars(self):
                    _orig_vs_init_vars(self)
                    self.non_max_wait = 0

                init_vars._pvm_no_wait = True
                VideoSubregion.init_vars = init_vars
        except Exception as e:
            print(f"pvm: video_subregion non_max_wait hook skipped: {e}", file=sys.stderr)

        _orig_may_use_scrolling = getattr(WindowVideoSource, "may_use_scrolling", None)
        if callable(_orig_may_use_scrolling) and not getattr(_orig_may_use_scrolling, "_pvm_scroll", False):
            def may_use_scrolling(self, image, options):
                if (getattr(self, "supports_scrolling", False)
                        and "video" not in getattr(self, "content_types", ())):
                    try:
                        if (image.get_width() * image.get_height() >= _SMALL_LOSSLESS_PIXELS
                                and len(getattr(self, "_pvm_px_hist", ())) >= 2):
                            self.last_scroll_event = monotonic()
                    except Exception:
                        pass
                return _orig_may_use_scrolling(self, image, options)

            may_use_scrolling._pvm_scroll = True
            WindowVideoSource.may_use_scrolling = may_use_scrolling

        _orig_do_video_encode = getattr(WindowVideoSource, "do_video_encode", None)
        if callable(_orig_do_video_encode) and not getattr(_orig_do_video_encode, "_pvm_bgra_fix", False):
            def do_video_encode(self, encoding, image, options):
                if _normalize_video_pixel_format(self, image) == "fallback":
                    if self.may_use_scrolling(image, options):
                        return ()
                    return self.video_fallback(image, options, info="alpha window")
                return _orig_do_video_encode(self, encoding, image, options)

            do_video_encode._pvm_bgra_fix = True
            WindowVideoSource.do_video_encode = do_video_encode
    except Exception as e:
        print(f"pvm: scroll motion hook skipped: {e}", file=sys.stderr)


def _wrap_window_source_instance(ws, executor):
    orig_call = getattr(ws, "call_in_encode_thread", None)
    if not callable(orig_call) or getattr(orig_call, "_pvm_parallel", False):
        return False
    conn = getattr(orig_call, "__self__", None)
    orig_qp = getattr(ws, "queue_packet", None)
    if callable(orig_qp) and not getattr(orig_qp, "_pvm_locked", False):
        pkt_lock = getattr(conn, "_pvm_pkt_lock", None) if conn is not None else None
        if pkt_lock is None:
            pkt_lock = threading.Lock()
            if conn is not None:
                try:
                    conn._pvm_pkt_lock = pkt_lock
                except Exception:
                    pass

        def locked_queue_packet(*a, **kw):
            with pkt_lock:
                return orig_qp(*a, **kw)

        locked_queue_packet._pvm_locked = True
        ws.queue_packet = locked_queue_packet

    key = (id(conn), getattr(ws, "wid", 0), id(ws))

    def per_window_call(optional, fn, *fn_args):
        if conn is not None:
            stats = getattr(conn, "statistics", None)
            cwq = getattr(stats, "compression_work_qsizes", None)
            if cwq is not None:
                cwq.append((monotonic(), executor.qsize(key)))

        def _run():
            if optional and conn is not None and getattr(conn, "is_closed", lambda: False)():
                return
            fn(*fn_args)

        executor.submit(key, _run)

    per_window_call._pvm_parallel = True
    ws.call_in_encode_thread = per_window_call
    return True


def _install_parallel_window_encoders():
    global _pvm_enc_executor
    try:
        import atexit
        orig_init = WindowSource.__init__
        if getattr(orig_init, "_pvm_parallel", False):
            return True

        executor = _PerWindowSerialExecutor()
        _pvm_enc_executor = executor
        atexit.register(executor.shutdown, False)

        def __init__(self, *args, **kwargs):
            orig_init(self, *args, **kwargs)
            _wrap_window_source_instance(self, executor)

        __init__._pvm_parallel = True
        WindowSource.__init__ = __init__
        return True
    except Exception as e:
        print(f"pvm: parallel encode pool skipped: {e}", file=sys.stderr)
        return False


def _install_multiwindow_batch_policy():
    try:
        from xpra.server.window import batch_delay_calculator as bdc
    except Exception as e:
        print(f"pvm: multiwindow batch policy skipped: {e}", file=sys.stderr)
        return False
    orig_calc = getattr(bdc, "calculate_batch_delay", None)
    if not callable(orig_calc):
        print("pvm: multiwindow batch policy skipped: calculate_batch_delay missing",
              file=sys.stderr)
        return False
    if getattr(orig_calc, "_pvm_capped", False):
        return True

    def calculate_batch_delay(wid, window_dimensions, has_focus,
                              other_is_fullscreen, other_is_maximized, is_OR,
                              soft_expired, batch, global_statistics, statistics,
                              bandwidth_limit=0, jitter=0, *args, **kwargs):
        res = orig_calc(wid, window_dimensions, has_focus,
                        other_is_fullscreen, False, is_OR,
                        soft_expired, batch, global_statistics, statistics,
                        bandwidth_limit, jitter, *args, **kwargs)
        try:
            qsize = 0
            if global_statistics is not None:
                if hasattr(global_statistics, "get_damage_pixels"):
                    qsize = len(global_statistics.get_damage_pixels(wid))
                else:
                    qsize = int(getattr(global_statistics, "damage_packet_queue_size", 0) or 0)
            _cap_batch_delay(batch, window=None, damage_packet_queue_size=qsize)
        except Exception:
            pass
        return res

    calculate_batch_delay._pvm_capped = True
    bdc.calculate_batch_delay = calculate_batch_delay
    compress_mod = sys.modules.get("xpra.server.window.compress")
    if compress_mod is not None and callable(getattr(compress_mod, "calculate_batch_delay", None)):
        compress_mod.calculate_batch_delay = calculate_batch_delay
    return True


_install_sharp_encoding_policy()
_install_parallel_window_encoders()
_install_multiwindow_batch_policy()

from xpra.net.lz4.lz4 import compress as lz4_compress  # noqa: E402

_make_data_packet = WindowSource.make_data_packet


def _lz4_ratio(image):
    """lz4's ratio on 8 strips of rows spread over the image, a 32nd of it."""
    if image.get_bytesperpixel() != 4:
        return None
    h = image.get_height()
    stride = image.get_rowstride()
    rows = max(1, h // 256)
    pixels = memoryview(image.get_pixels())
    data = b"".join(pixels[(i * h // 8) * stride:(i * h // 8 + rows) * stride] for i in range(8))
    return len(lz4_compress(data)) / len(data)


def _last_rgb(self):
    for when, coding, pixels, _bpp, csize, _elapsed in reversed(tuple(self.statistics.encoding_stats)):
        if coding.startswith("rgb") and pixels >= _LOSSLESS_PIXELS:
            return when, csize <= _RGB_GOOD_RATIO * 4 * pixels
    return 0.0, False


def make_data_packet(self, damage_time, process_damage_time, image, coding, sequence, options, flush=0):
    rgb = "rgb32" if self.image_depth > 24 and self.client_bit_depth > 24 else "rgb24"
    if (coding in ("jpeg", "webp") and not self.has_shape and rgb in self._encoders
            and image.get_width() * image.get_height() >= _LOSSLESS_PIXELS):
        now = monotonic()
        rgb_at, rgb_ok = _last_rgb(self)
        judged_at, judged_ok = getattr(self, "_pvm_rgb_judged", (0.0, False))
        if now - rgb_at < _RGB_JUDGED_SECONDS and rgb_at >= judged_at:
            ok = rgb_ok
        elif now - judged_at < _RGB_JUDGED_SECONDS:
            ok = judged_ok
        else:
            ratio = _lz4_ratio(image)
            ok = ratio is not None and ratio <= _RGB_GOOD_RATIO
            self._pvm_rgb_judged = (now, ok)
        if ok:
            coding = rgb
    return _make_data_packet(self, damage_time, process_damage_time, image, coding, sequence, options, flush)


WindowSource.make_data_packet = make_data_packet

def _is_input_passthrough(window):
    """Return True when an X11 window has an empty ShapeInput region (0 rects),
    meaning X11 routes pointer/touch events straight through it."""
    xid = getattr(window, "xid", 0)
    if not xid:
        return False
    try:
        from xpra.x11.bindings.shape import XShapeBindings
        from xpra.x11.error import xswallow
        with xswallow:
            rects = XShapeBindings().XShapeGetRectangles(xid, 2)
            return rects is not None and len(rects) == 0
    except Exception:
        return False
    return False


_BUSY_CURSOR_NAMES = frozenset(("left_ptr", "default", "arrow", "top_left_arrow"))
_PROGRESS_ANIM_INTERVAL_MS = 60
_startup_tracker = None
_startup_assembler = _StartupMessageAssembler()
_startup_sock = None
_progress_cursor_cache = {}
_progress_cursor_serial = 0x50564D00
_progress_anim_timer = 0
_progress_anim_idx = 0


def _extract_cursor_size(sizes, fallback=24):
    """Extract an integer cursor size from Xpra's sizes tuple/pair/int."""
    if isinstance(sizes, (list, tuple)) and sizes:
        first = sizes[0]
        if isinstance(first, (list, tuple)) and first:
            first = first[0]
        try:
            val = int(first)
            if val > 0:
                return val
        except (TypeError, ValueError):
            pass
    elif isinstance(sizes, (int, float)) and not isinstance(sizes, bool):
        val = int(sizes)
        if val > 0:
            return val
    return int(fallback)


def _unpremultiply_bgra_to_rgba(raw):
    """Convert little-endian premultiplied BGRA pixels to straight RGBA."""
    n = len(raw) - (len(raw) % 4)
    out = bytearray(n)
    mv = memoryview(raw)
    for i in range(0, n, 4):
        b = mv[i]
        g = mv[i + 1]
        r = mv[i + 2]
        a = mv[i + 3]
        if a == 0:
            continue
        if a == 255:
            out[i] = r
            out[i + 1] = g
            out[i + 2] = b
            out[i + 3] = 255
        else:
            half = a >> 1
            nr = (r * 255 + half) // a
            ng = (g * 255 + half) // a
            nb = (b * 255 + half) // a
            out[i] = 255 if nr > 255 else nr
            out[i + 1] = 255 if ng > 255 else ng
            out[i + 2] = 255 if nb > 255 else nb
            out[i + 3] = a
    return bytes(out)


def _resolve_cursor_theme(home_dir=None, resource_manager=None, env=None):
    """Resolve the active Xcursor theme consistent with :100 apps."""
    if resource_manager is None:
        try:
            from xpra.x11.bindings.core import get_root_xid
            from xpra.x11.prop import prop_get
            resource_manager = prop_get(get_root_xid(), "RESOURCE_MANAGER", "latin1", ignore_errors=True)
        except Exception:
            resource_manager = None
    if resource_manager:
        for line in str(resource_manager).splitlines():
            k, sep, v = line.partition(":")
            if sep and k.strip() == "Xcursor.theme":
                theme = v.strip()
                if theme:
                    return theme
    env_map = os.environ if env is None else env
    theme = str(env_map.get("XCURSOR_THEME", "") or "").strip()
    if theme:
        return theme
    if home_dir is None:
        home_dir = os.path.expanduser("~")
    ini_path = os.path.join(home_dir, ".config", "gtk-3.0", "settings.ini")
    try:
        with open(ini_path, "r", encoding="utf-8", errors="ignore") as f:
            in_settings = False
            for raw_line in f:
                line = raw_line.strip()
                if not line or line.startswith("#") or line.startswith(";"):
                    continue
                if line.startswith("[") and line.endswith("]"):
                    in_settings = (line[1:-1].strip().lower() == "settings")
                    continue
                if in_settings:
                    k, sep, v = line.partition("=")
                    if sep and k.strip() == "gtk-cursor-theme-name":
                        theme = v.strip()
                        if theme:
                            return theme
    except OSError:
        pass
    return None


def _is_or_or_tray(window):
    try:
        if hasattr(window, "is_OR") and window.is_OR():
            return True
    except Exception:
        pass
    try:
        if hasattr(window, "is_tray") and window.is_tray():
            return True
    except Exception:
        pass
    return False


def _source_is_win32(ss):
    plat = str(getattr(ss, "client_platform", "") or getattr(ss, "platform", "") or "").lower()
    return plat.startswith("win")


def _has_win32_client(srv):
    if srv is None:
        return False
    for ss in list(getattr(srv, "_server_sources", {}).values()):
        if _source_is_win32(ss):
            return True
    return False


def _get_source_cursor_size(ss, srv=None):
    for obj in (ss, srv):
        if obj is None:
            continue
        fn = getattr(obj, "get_default_cursor_size", None)
        if callable(fn):
            try:
                sz = _extract_cursor_size(fn(), 0)
                if sz > 0:
                    return sz
            except Exception:
                pass
        for attr in ("default_cursor_size", "cursor_size"):
            val = getattr(obj, attr, None)
            if val is not None:
                sz = _extract_cursor_size(val, 0)
                if sz > 0:
                    return sz
    return 24


def _load_progress_cursor_frames(size=24, theme=None):
    """Load all animation frames of Xcursor 'progress' (fallback 'left_ptr_watch')
    via libXcursor.so.1, converted to straight RGBA bytes and cached by (theme, size)."""
    sz = max(16, int(size or 24))
    if theme is None:
        theme = _resolve_cursor_theme()
    cache_key = (theme or "", sz)
    if cache_key in _progress_cursor_cache:
        return _progress_cursor_cache[cache_key]
    result = None
    try:
        class _XcursorImage(ctypes.Structure):
            _fields_ = [
                ("version", ctypes.c_uint32),
                ("size", ctypes.c_uint32),
                ("width", ctypes.c_uint32),
                ("height", ctypes.c_uint32),
                ("xhot", ctypes.c_uint32),
                ("yhot", ctypes.c_uint32),
                ("delay", ctypes.c_uint32),
                ("pixels", ctypes.POINTER(ctypes.c_uint32)),
            ]

        class _XcursorImages(ctypes.Structure):
            _fields_ = [
                ("nimage", ctypes.c_int),
                ("images", ctypes.POINTER(ctypes.POINTER(_XcursorImage))),
                ("name", ctypes.c_char_p),
            ]

        lib_path = ctypes.util.find_library("Xcursor") or "libXcursor.so.1"
        lib = ctypes.CDLL(lib_path)
        lib.XcursorLibraryLoadImages.restype = ctypes.POINTER(_XcursorImages)
        lib.XcursorLibraryLoadImages.argtypes = [ctypes.c_char_p, ctypes.c_char_p, ctypes.c_int]
        lib.XcursorImagesDestroy.argtypes = [ctypes.POINTER(_XcursorImages)]
        theme_arg = theme.encode("utf-8") if theme else None
        imgs_p = None
        for cname in (b"progress", b"left_ptr_watch"):
            imgs_p = lib.XcursorLibraryLoadImages(cname, theme_arg, sz)
            if imgs_p and imgs_p.contents.nimage > 0:
                break
            if imgs_p:
                lib.XcursorImagesDestroy(imgs_p)
                imgs_p = None
        if imgs_p:
            try:
                imgs = imgs_p.contents
                n = int(imgs.nimage)
                frames = []
                delays = []
                w = h = xhot = yhot = 0
                for i in range(n):
                    img_p = imgs.images[i]
                    if not img_p:
                        continue
                    img = img_p.contents
                    fw, fh = int(img.width), int(img.height)
                    if fw <= 0 or fh <= 0 or not img.pixels:
                        continue
                    if not frames:
                        w, h = fw, fh
                        xhot, yhot = int(img.xhot), int(img.yhot)
                    elif fw != w or fh != h:
                        continue
                    raw = ctypes.string_at(img.pixels, fw * fh * 4)
                    rgba = _unpremultiply_bgra_to_rgba(raw)
                    frames.append(rgba)
                    d_ms = int(img.delay)
                    delays.append(d_ms if d_ms > 0 else 16)
                if frames:
                    blob = zlib.compress(b"".join(frames), 6)
                    result = {
                        "w": w,
                        "h": h,
                        "xhot": xhot,
                        "yhot": yhot,
                        "delays": tuple(delays),
                        "frames": tuple(frames),
                        "zlib": blob,
                    }
            finally:
                lib.XcursorImagesDestroy(imgs_p)
    except Exception:
        result = None
    _progress_cursor_cache[cache_key] = result
    return result


def _send_progress_cursor(ss, force=False):
    if not getattr(ss, "_pvm_busy_cap", False):
        return
    size = _get_source_cursor_size(ss, _server)
    theme = _resolve_cursor_theme() or ""
    sent_key = getattr(ss, "_pvm_progress_cursor_key", None)
    if not force and sent_key == (theme, size):
        return
    info = _load_progress_cursor_frames(size, theme=theme or None)
    if info is None:
        return
    try:
        from xpra.net.compression import Compressed
        ss.send(
            "pvm-progress-cursor",
            info["w"],
            info["h"],
            info["xhot"],
            info["yhot"],
            list(info["delays"]),
            Compressed("pvm-cursor", info["zlib"]),
        )
        ss._pvm_progress_cursor_key = (theme, size)
    except Exception as e:
        print("pvm: send progress cursor: %s" % e, file=sys.stderr)


def _stop_progress_anim_timer():
    global _progress_anim_timer
    if _progress_anim_timer:
        tid, _progress_anim_timer = _progress_anim_timer, 0
        try:
            GLib.source_remove(tid)
        except Exception:
            pass


def _tick_progress_anim():
    global _progress_anim_timer, _progress_anim_idx
    srv = _server
    if (
        srv is None
        or _startup_tracker is None
        or not _startup_tracker.busy
        or _has_win32_client(srv)
    ):
        _progress_anim_timer = 0
        return False
    sources = [
        ss for ss in list(getattr(srv, "_server_sources", {}).values())
        if not _source_is_win32(ss) and not getattr(ss, "_pvm_busy_cap", False)
    ]
    if not sources:
        _progress_anim_timer = 0
        return False
    _progress_anim_idx += 1
    for ss in sources:
        send_cursor = getattr(ss, "send_cursor", None)
        if callable(send_cursor):
            try:
                send_cursor()
            except Exception:
                pass
    return True


def _start_progress_anim_timer():
    global _progress_anim_timer, _progress_anim_idx
    if _progress_anim_timer:
        return
    _progress_anim_idx = 0
    _progress_anim_timer = GLib.timeout_add(_PROGRESS_ANIM_INTERVAL_MS, _tick_progress_anim)


def _on_busy_changed(busy):
    srv = _server
    if srv is None:
        return
    flag = bool(busy)
    meta = {"pvm-busy": flag}
    sources = list(getattr(srv, "_server_sources", {}).values())
    for wid, window in list(getattr(srv, "_id_to_window", {}).items()):
        if _is_or_or_tray(window):
            continue
        for ss in sources:
            try:
                ss.send("window-metadata", wid, meta)
            except Exception as e:
                print("pvm: send busy metadata: %s" % e, file=sys.stderr)
    has_non_win32 = False
    for ss in sources:
        if getattr(ss, "_pvm_busy_cap", False):
            if flag:
                _send_progress_cursor(ss)
            try:
                ss.send("pvm-busy", flag)
            except Exception as e:
                print("pvm: send session busy: %s" % e, file=sys.stderr)
        if not _source_is_win32(ss) and not getattr(ss, "_pvm_busy_cap", False):
            has_non_win32 = True
            send_cursor = getattr(ss, "send_cursor", None)
            if callable(send_cursor):
                try:
                    send_cursor()
                except Exception:
                    pass
    if flag and has_non_win32:
        _start_progress_anim_timer()
    else:
        _stop_progress_anim_timer()


def _startup_schedule(delay_s, cb):
    ms = max(1, int(round(delay_s * 1000.0)))
    return GLib.timeout_add(ms, lambda: (cb(), False)[1])


def _startup_cancel(token):
    try:
        GLib.source_remove(token)
    except Exception:
        pass


def _on_startup_sock_readable(_fd, _cond):
    sock = _startup_sock
    tracker = _startup_tracker
    if sock is None or tracker is None:
        return False
    while True:
        try:
            data = sock.recv(4096)
        except BlockingIOError:
            break
        except OSError:
            break
        if not data:
            break
        try:
            parts = data.decode("utf-8", errors="replace").strip().split(None, 1)
        except Exception:
            continue
        if len(parts) != 2:
            continue
        action, sid = parts[0], parts[1].strip()
        if not sid:
            continue
        if action == "new":
            origin = getattr(_server, "_has_focus", 0) or 0
            tracker.start(sid, origin_wid=origin, synthetic=not sid.startswith("pvm-host-"))
        elif action == "remove":
            tracker.remove(sid)
    return True


if os.environ.get("PVM_DESKTOP") != "1":
    _startup_tracker = _StartupTracker(
        now_fn=monotonic,
        schedule_fn=_startup_schedule,
        cancel_fn=_startup_cancel,
        on_busy_changed=_on_busy_changed,
    )
    try:
        _rt = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"
        _pvm_dir = os.path.join(_rt, "pvm")
        os.makedirs(_pvm_dir, mode=0o700, exist_ok=True)
        _sock_path = os.path.join(_pvm_dir, "startup-100.sock")
        try:
            if os.path.exists(_sock_path):
                os.unlink(_sock_path)
        except OSError:
            pass
        _startup_sock = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
        _startup_sock.bind(_sock_path)
        os.chmod(_sock_path, 0o600)
        _startup_sock.setblocking(False)
        GLib.io_add_watch(_startup_sock.fileno(), GLib.IO_IN, _on_startup_sock_readable)
    except OSError as _e:
        print(f"pvm: startup notify socket failed: {_e}", file=sys.stderr)
        _startup_sock = None


def _patch_x11_common(mod):
    extras = ("_NET_STARTUP_ID", "_NET_STARTUP_INFO", "_NET_STARTUP_INFO_BEGIN")
    no_supported = set(getattr(mod, "NO_NET_SUPPORTED", ()) or ())
    for attr in ("DEFAULT_NET_SUPPORTED", "NET_SUPPORTED"):
        supported = getattr(mod, attr, None)
        if supported is None:
            continue
        to_add = [atom for atom in extras if atom not in supported and (attr == "DEFAULT_NET_SUPPORTED" or atom not in no_supported)]
        if not to_add:
            continue
        if isinstance(supported, list):
            supported.extend(to_add)
        elif isinstance(supported, tuple):
            setattr(mod, attr, supported + tuple(to_add))


def _patch_wm(mod):
    wm_cls = getattr(mod, "Wm", None)
    if wm_cls is None:
        return
    orig_got_wm = getattr(wm_cls, "_got_wm_selection", None)
    if callable(orig_got_wm):
        def _got_wm_selection(self, *args, **kwargs):
            res = orig_got_wm(self, *args, **kwargs)
            try:
                from xpra.x11.bindings.core import constants, get_root_xid
                from xpra.x11.bindings.window import X11WindowBindings
                from xpra.x11.error import xswallow
                with xswallow:
                    X11WindowBindings().addXSelectInput(
                        get_root_xid(), constants["PropertyChangeMask"]
                    )
            except Exception as e:
                print(f"pvm: add root PropertyChangeMask failed: {e}", file=sys.stderr)
            return res

        wm_cls._got_wm_selection = _got_wm_selection
    orig = getattr(wm_cls, "do_x11_client_message_event", None)
    if not callable(orig):
        return

    def do_x11_client_message_event(self, event):
        if _startup_tracker is not None:
            mtype = getattr(event, "message_type", None)
            if mtype in ("_NET_STARTUP_INFO_BEGIN", "_NET_STARTUP_INFO"):
                sender = int(getattr(event, "window", 0) or 0)
                data = getattr(event, "data", b"")
                msg = _startup_assembler.feed(
                    sender, data, begin=(mtype == "_NET_STARTUP_INFO_BEGIN")
                )
                if msg is not None:
                    action, sid = msg
                    if action == "new":
                        origin = getattr(_server, "_has_focus", 0) or 0
                        _startup_tracker.start(sid, origin_wid=origin, synthetic=False)
                    elif action == "remove":
                        _startup_tracker.remove(sid, from_x11=True)
                return
        return orig(self, event)

    wm_cls.do_x11_client_message_event = do_x11_client_message_event


def _patch_cursor(mod):
    cls = getattr(mod, "XCursorServer", None)
    if cls is None:
        return
    orig = getattr(cls, "get_cursor_data", None)
    if not callable(orig):
        return

    def get_cursor_data(self, skip_default=True):
        global _progress_cursor_serial
        data = orig(self, skip_default=skip_default)
        if (
            not data
            or _startup_tracker is None
            or not _startup_tracker.busy
            or _has_win32_client(_server)
        ):
            return data
        try:
            items = list(data)
            cursor = items[0]
            sizes = items[1] if len(items) > 1 else ()
            size = _extract_cursor_size(sizes, 24)
            if cursor is None:
                info = _load_progress_cursor_frames(size)
                if info is None:
                    return data
                frames = info["frames"]
                raw = frames[_progress_anim_idx % len(frames)]
                _progress_cursor_serial += 1
                items[0] = (0, 0, info["w"], info["h"], info["xhot"], info["yhot"], _progress_cursor_serial, raw, "")
                return tuple(items)
            if not isinstance(cursor, (list, tuple)) or len(cursor) < 9:
                return data
            clist = list(cursor)
            raw_name = clist[8]
            if isinstance(raw_name, (bytes, bytearray)):
                cname = raw_name.decode("utf-8", "ignore").strip().lower()
            elif raw_name is not None:
                cname = str(raw_name).strip().lower()
            else:
                cname = ""
            if cname in _BUSY_CURSOR_NAMES:
                pass
            elif cname == "":
                w0, h0, xhot0, yhot0 = int(clist[2]), int(clist[3]), int(clist[4]), int(clist[5])
                if not (w0 > 0 and h0 > 0 and 0 <= xhot0 <= max(3, w0 // 5) and 0 <= yhot0 <= max(3, h0 // 5)):
                    return data
            else:
                return data
            info = _load_progress_cursor_frames(size)
            if info is not None:
                frames = info["frames"]
                raw = frames[_progress_anim_idx % len(frames)]
                clist[2] = info["w"]
                clist[3] = info["h"]
                clist[4] = info["xhot"]
                clist[5] = info["yhot"]
                _progress_cursor_serial += 1
                clist[6] = _progress_cursor_serial
                clist[7] = raw
                # Clear name so clients do not bypass the animated frame with a static local theme cursor.
                clist[8] = ""
            items[0] = tuple(clist)
            return tuple(items)
        except Exception:
            return data

    cls.get_cursor_data = get_cursor_data


def _patch_metadata(mod):
    orig = mod.make_window_metadata

    def make_window_metadata(window, propname, skip_defaults=False):
        res = orig(window, propname, skip_defaults)
        if propname == "xid":
            passthru = _is_input_passthrough(window)
            window._pvm_pass_input = passthru
            if passthru:
                res = {} if res is None else dict(res)
                res["pvm-pass-input"] = True
            if _startup_tracker is not None and _startup_tracker.busy and not _is_or_or_tray(window):
                res = {} if res is None else dict(res)
                res["pvm-busy"] = True
        return res

    mod.make_window_metadata = make_window_metadata


def _patch_core_shape(core_module):
    CoreX11WindowModel = getattr(core_module, "CoreX11WindowModel", None)
    if CoreX11WindowModel is None or getattr(CoreX11WindowModel, "_pvm_shape_hooked", False):
        return
    orig_call_setup = CoreX11WindowModel.call_setup
    shape_event = CoreX11WindowModel.do_x11_shape_event
    xshape_ready = [False]

    def call_setup(self, *args, **kwargs):
        if not xshape_ready[0]:
            try:
                from xpra.x11.bindings.shape import XShapeBindings, init_xshape_events
                if XShapeBindings().hasXShape():
                    init_xshape_events()
                    xshape_ready[0] = True
            except Exception:
                pass
        return orig_call_setup(self, *args, **kwargs)

    def do_x11_shape_event(self, event):
        shape_event(self, event)
        passthru = _is_input_passthrough(self)
        if passthru != getattr(self, "_pvm_pass_input", False):
            self._pvm_pass_input = passthru
            srv = _server
            if srv is not None:
                wid = getattr(srv, "_window_to_id", {}).get(self, 0)
                if wid:
                    for ss in list(srv._server_sources.values()):
                        try:
                            ss.send("window-metadata", wid, {"pvm-pass-input": passthru})
                        except Exception as e:
                            print("pvm: send pass-input: %s" % e, file=sys.stderr)

    CoreX11WindowModel.call_setup = call_setup
    CoreX11WindowModel.do_x11_shape_event = do_x11_shape_event
    CoreX11WindowModel._pvm_shape_hooked = True


def _patch_frames(window_module):
    from xpra.x11.error import xswallow
    from xpra.x11.models import core as core_module
    from xpra.x11.models.base import BaseWindowModel
    from xpra.x11.models.core import CoreX11WindowModel

    sync = CoreX11WindowModel._sync_frame
    update_state = BaseWindowModel.update_wm_state

    def sync_frame(self, *args):
        if isinstance(self, BaseWindowModel) and self.get_property("fullscreen"):
            with xswallow:
                self.array_set("_NET_FRAME_EXTENTS", "u32", (0, 0, 0, 0))
            return
        sync(self, *args)

    def update_wm_state(self, prop, b):
        update_state(self, prop, b)
        if prop == "fullscreen":
            self._sync_frame()

    CoreX11WindowModel._sync_frame = sync_frame
    # the property handlers hold the function itself
    for cls in (CoreX11WindowModel, BaseWindowModel, window_module.WindowModel):
        handlers = cls.__dict__.get("_py_property_handlers")
        if handlers and handlers.get("frame") is sync:
            handlers["frame"] = sync_frame
    BaseWindowModel.update_wm_state = update_wm_state
    _patch_core_shape(core_module)


def _is_model_resizable(window):
    try:
        if hasattr(window, "is_OR") and window.is_OR():
            return False
        if hasattr(window, "is_tray") and window.is_tray():
            return False
        if window.get_property("fullscreen") or window.get_property("maximized"):
            return False
    except Exception:
        return False
    sc = None
    try:
        sc = window.get_property("size-constraints")
    except Exception:
        pass
    if sc:
        if sc.get("resizable") is False:
            return False
        mins = sc.get("minimum-size")
        maxs = sc.get("maximum-size")
        if (mins and maxs and len(mins) >= 2 and len(maxs) >= 2
                and int(mins[0]) > 0 and int(mins[1]) > 0
                and int(maxs[0]) > 0 and int(maxs[1]) > 0
                and int(mins[0]) >= int(maxs[0]) and int(mins[1]) >= int(maxs[1])):
            return False
    return True


def _clamp_model_to_monitor(window, initial=False):
    if not _is_model_resizable(window):
        return
    from xpra.x11.bindings.window import X11WindowBindings
    from xpra.x11.error import xswallow
    with xswallow:
        screens = _monitors().geometries()
        if not screens:
            return
        x11w = X11WindowBindings()
        if initial:
            geom = x11w.getGeometry(window.xid)
            if not geom:
                return
            pos = window.get_property("requested-position") or geom[:2]
            size = window.get_property("requested-size") or geom[2:4]
            x, y = int(pos[0]), int(pos[1])
            w, h = int(size[0]), int(size[1])
            left = right = top = bottom = 0
        else:
            geom = window.get_property("geometry")
            if not geom or len(geom) < 4:
                return
            x, y, w, h = int(geom[0]), int(geom[1]), int(geom[2]), int(geom[3])
            frame = window.get_property("frame") or (0, 0, 0, 0)
            left, right, top, bottom = (int(v) for v in ( tuple(frame) + (0, 0, 0, 0) )[:4])
        if w <= 0 or h <= 0:
            return
        cx, cy = x + w // 2, y + h // 2
        mx, my, mw, mh = next(
            (m for m in screens if m[0] <= cx < m[0] + m[2] and m[1] <= cy < m[1] + m[3]),
            screens[0],
        )
        avail_w = max(1, mw - left - right)
        avail_h = max(1, mh - top - bottom)
        sc = window.get_property("size-constraints") or {}
        mins = sc.get("minimum-size") or (1, 1)
        min_w = max(1, int(mins[0])) if len(mins) >= 2 else 1
        min_h = max(1, int(mins[1])) if len(mins) >= 2 else 1
        nw = max(min_w, min(w, avail_w)) if w > avail_w else w
        nh = max(min_h, min(h, avail_h)) if h > avail_h else h
        nx = max(mx + left, min(x, mx + mw - right - nw)) if (nw != w or x < mx or x + nw + right > mx + mw) else x
        ny = max(my + top, min(y, my + mh - bottom - nh)) if (nh != h or y < my or y + nh + bottom > my + mh) else y
        if nw == w and nh == h and nx == x and ny == y:
            return
        if initial:
            if nw != w or nh != h:
                x11w.ResizeWindow(window.xid, nw, nh)
                window._internal_set_property("requested-size", (nw, nh))
            if (nx != x or ny != y) and window.get_property("set-initial-position"):
                x11w.MoveWindow(window.xid, nx, ny)
                window._internal_set_property("requested-position", (nx, ny))
        elif hasattr(window, "_do_update_client_geometry"):
            window._do_update_client_geometry(nx, ny, nw, nh)


def _patch_placement(window_module):
    from xpra.x11.bindings.core import X11CoreBindings
    from xpra.x11.bindings.window import X11WindowBindings
    from xpra.x11.error import xswallow

    read = window_module.WindowModel._read_initial_X11_properties

    def parent_area(xid):
        """Where the parent is on the screen: a managed window sits at 0, 0
        in its frame, which is where the client shows it."""
        x11 = X11WindowBindings()
        root = _monitors().root
        if not xid or not x11.is_mapped(xid):
            return None
        geom = x11.getGeometry(xid)
        frame = x11.getParent(xid)
        if not geom or not frame:
            return None
        if frame == root:
            return tuple(geom[:4])
        # a frame that is not shown is parked off the root
        framegeom = x11.getGeometry(frame)
        if not framegeom or x11.getParent(frame) != root or not x11.is_mapped(frame):
            return None
        return framegeom[0], framegeom[1], geom[2], geom[3]

    def read_initial(self):
        read(self)
        try:
            _clamp_model_to_monitor(self, initial=True)
        except Exception as e:
            print(f"pvm: cannot clamp window {self.xid:#x}: {e}", file=sys.stderr)
        # the server takes a window's position from its size hints, where
        # it is obsolete and 0, 0: GTK dialogs came with 0, 0 to keep
        if self.get_property("set-initial-position") and tuple(self.get_property("requested-position") or ()) != (0, 0):
            return
        try:
            place(self)
        except Exception as e:
            print(f"pvm: cannot place window {self.xid:#x}: {e}", file=sys.stderr)

    def place(self):
        parent = self.get_property("transient-for") or 0
        if not parent and "DIALOG" not in (self.get_property("window-type") or ()):
            return
        w, h = self.get_property("requested-size")
        with xswallow:
            screens = _monitors().geometries()
            area = parent_area(parent)
            if area:
                cx, cy = area[0] + area[2] // 2, area[1] + area[3] // 2
            else:
                cx, cy = X11CoreBindings().query_pointer()[:2]
            mx, my, mw, mh = next((m for m in screens if m[0] <= cx < m[0] + m[2] and m[1] <= cy < m[1] + m[3]),
                                  screens[0])
            if not area:
                area = mx, my, mw, mh
            x = area[0] + (area[2] - w) // 2
            y = area[1] + (area[3] - h) // 2
            # inside the monitor, its top left first so the title stays on it
            x = max(mx, min(x, mx + mw - w))
            y = max(my, min(y, my + mh - h))
            X11WindowBindings().MoveWindow(self.xid, x, y)
            self._internal_set_property("set-initial-position", True)
            self._internal_set_property("requested-position", (x, y))

    window_module.WindowModel._read_initial_X11_properties = read_initial


class _MonitorInfo(ctypes.Structure):
    _fields_ = [("name", ctypes.c_ulong), ("primary", ctypes.c_int), ("automatic", ctypes.c_int),
                ("noutput", ctypes.c_int), ("x", ctypes.c_int), ("y", ctypes.c_int),
                ("width", ctypes.c_int), ("height", ctypes.c_int),
                ("mwidth", ctypes.c_int), ("mheight", ctypes.c_int),
                ("outputs", ctypes.POINTER(ctypes.c_ulong))]


class _Monitors:
    """The client's monitors as RandR monitors of the X screen, which Xvfb
    keeps only while the connection that set them is open."""

    def __init__(self):
        x11 = ctypes.CDLL(ctypes.util.find_library("X11"))
        xrr = ctypes.CDLL(ctypes.util.find_library("Xrandr"))
        x11.XOpenDisplay.restype = ctypes.c_void_p
        x11.XOpenDisplay.argtypes = [ctypes.c_char_p]
        x11.XDefaultRootWindow.restype = ctypes.c_ulong
        x11.XDefaultRootWindow.argtypes = [ctypes.c_void_p]
        x11.XInternAtom.restype = ctypes.c_ulong
        x11.XInternAtom.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int]
        x11.XSendEvent.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_long, ctypes.c_void_p]
        x11.XFlush.argtypes = [ctypes.c_void_p]
        x11.XSync.argtypes = [ctypes.c_void_p, ctypes.c_int]
        for f in (x11.XDisplayWidth, x11.XDisplayHeight, x11.XDisplayWidthMM, x11.XDisplayHeightMM):
            f.argtypes = [ctypes.c_void_p, ctypes.c_int]
        xrr.XRRGetMonitors.restype = ctypes.POINTER(_MonitorInfo)
        xrr.XRRGetMonitors.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.POINTER(ctypes.c_int)]
        xrr.XRRFreeMonitors.argtypes = [ctypes.POINTER(_MonitorInfo)]
        xrr.XRRSetMonitor.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.POINTER(_MonitorInfo)]
        xrr.XRRDeleteMonitor.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_ulong]
        self.x11, self.xrr = x11, xrr
        self.display = x11.XOpenDisplay(None)
        if not self.display:
            raise RuntimeError("cannot open the display")
        self.root = x11.XDefaultRootWindow(self.display)
        self.count = 0

    def geometries(self):
        """The monitors as (x, y, width, height), or the screen."""
        n = ctypes.c_int()
        mons = self.xrr.XRRGetMonitors(self.display, self.root, 1, ctypes.byref(n))
        try:
            found = [(m.x, m.y, m.width, m.height) for m in mons[:n.value] if m.width > 0 and m.height > 0]
        finally:
            if mons:
                self.xrr.XRRFreeMonitors(mons)
        return found or [(0, 0, self.x11.XDisplayWidth(self.display, 0), self.x11.XDisplayHeight(self.display, 0))]

    def _list(self):
        n = ctypes.c_int()
        mons = self.xrr.XRRGetMonitors(self.display, self.root, 0, ctypes.byref(n))
        try:
            return [(m.automatic, tuple(m.outputs[i] for i in range(m.noutput)))
                    for m in mons[:n.value]]
        finally:
            if mons:
                self.xrr.XRRFreeMonitors(mons)

    def set(self, geometries, primary):
        """Sets one monitor per (x, y, width, height). Each names the
        screen's one output: GTK leaves out a monitor without an output, and
        the monitor RandR makes of an output no monitor names goes away."""
        outputs = next((o for _auto, o in self._list() if o), ())
        out = (ctypes.c_ulong * 1)(*outputs[:1])
        # millimetres at the screen's own DPI, which Xpra sets for the client
        xmm = self.x11.XDisplayWidthMM(self.display, 0) / self.x11.XDisplayWidth(self.display, 0)
        ymm = self.x11.XDisplayHeightMM(self.display, 0) / self.x11.XDisplayHeight(self.display, 0)
        for i, (x, y, w, h) in enumerate(geometries):
            mon = _MonitorInfo(
                name=self.x11.XInternAtom(self.display, f"pvm-{i}".encode(), 0),
                primary=int(i == primary), noutput=len(outputs[:1]),
                x=x, y=y, width=w, height=h, mwidth=round(w * xmm), mheight=round(h * ymm),
                outputs=ctypes.cast(out, ctypes.POINTER(ctypes.c_ulong)))
            self.xrr.XRRSetMonitor(self.display, self.root, ctypes.byref(mon))
        for i in range(len(geometries), self.count):
            self.xrr.XRRDeleteMonitor(self.display, self.root,
                                      self.x11.XInternAtom(self.display, f"pvm-{i}".encode(), 0))
        self.count = len(geometries)
        self.x11.XSync(self.display, 0)


_monitor_conn = []


def _monitors():
    """The one connection that sets the monitors and reads them."""
    if not _monitor_conn:
        _monitor_conn.append(_Monitors())
    return _monitor_conn[0]


def _patch_monitors(seamless):
    from xpra.server.source.display import DisplayConnection
    from xpra.server.common import get_sources_by_type
    set_screen_size = seamless.SeamlessServer.set_screen_size

    def set_monitors(self, w, h):
        clients = get_sources_by_type(self, DisplayConnection)
        if len(clients) != 1:
            return
        mdefs = clients[0].get_monitor_definitions() or {}
        geometries, primary = [], 0
        for i in sorted(mdefs):
            x, y, mw, mh = mdefs[i].get("geometry", (0, 0, 0, 0))
            # clipped to the screen
            mw, mh = min(mw, w - x), min(mh, h - y)
            if mw > 0 and mh > 0:
                if mdefs[i].get("primary"):
                    primary = len(geometries)
                geometries.append((x, y, mw, mh))
        if len(geometries) < 2:
            geometries = [(0, 0, w, h)]
        _monitors().set(geometries, primary)

    def try_set_monitors(self, w, h):
        try:
            set_monitors(self, w, h)
        except Exception as e:
            print(f"pvm: cannot set the monitors: {e}", file=sys.stderr)

    def set_screen_size_monitors(self, desired_w, desired_h):
        # before the resize: apps read the monitors again when the screen
        # changes size, and not when only the monitors change
        try_set_monitors(self, desired_w, desired_h)
        size = set_screen_size(self, desired_w, desired_h)
        if tuple(size) != (desired_w, desired_h):
            try_set_monitors(self, *size)
        for win in list(getattr(self, "_id_to_window", {}).values()):
            try:
                _clamp_model_to_monitor(win, initial=False)
            except Exception:
                pass
        return size

    seamless.SeamlessServer.set_screen_size = set_screen_size_monitors

    orig_add_win = getattr(seamless.SeamlessServer, "_add_new_window", None)
    add_attr = "_add_new_window"
    if not callable(orig_add_win):
        orig_add_win = getattr(seamless.SeamlessServer, "_manage_client", None)
        add_attr = "_manage_client"
    if callable(orig_add_win):
        def _read_startup_id(window):
            try:
                if hasattr(window, "prop_get"):
                    val = window.prop_get("_NET_STARTUP_ID", "utf8", True)
                    if val:
                        return str(val).split("\x00", 1)[0].strip()
            except Exception:
                pass
            try:
                from xpra.x11.prop import prop_get
                val = prop_get(window.xid, "_NET_STARTUP_ID", "utf8", ignore_errors=True)
                if val:
                    return str(val).split("\x00", 1)[0].strip()
            except Exception:
                pass
            return ""

        def add_new_window_wrapped(self, window, *args, **kwargs):
            res = orig_add_win(self, window, *args, **kwargs)
            if _startup_tracker is not None and not _is_or_or_tray(window):
                wid = getattr(self, "_window_to_id", {}).get(window, 0)
                sid = _read_startup_id(window)
                _startup_tracker.on_window_mapped(wid, startup_id=sid, is_or=False, is_tray=False)
                if not getattr(window, "_pvm_title_hooked", False):
                    window._pvm_title_hooked = True
                    try:
                        def _on_title(_w, _pspec, _wid=wid):
                            _startup_tracker.on_window_title_changed(_wid, is_or=False, is_tray=False)
                        window.connect("notify::title", _on_title)
                    except Exception:
                        pass
            return res

        setattr(seamless.SeamlessServer, add_attr, add_new_window_wrapped)

    # Always forward _NET_ACTIVE_WINDOW / Above restacks to clients (even when
    # the X11 window already had focus inside the guest) so clicking a host
    # notification can unminimize and foreground the matching host window.
    orig_restack = getattr(seamless.SeamlessServer, "_restack_window", None)
    if callable(orig_restack):
        activate_seq = [0]

        def restack_window_activate(self, window, detail, sibling):
            orig_restack(self, window, detail, sibling)
            if detail != 0:
                return
            try:
                wid = self._window_to_id.get(window)
                if not wid:
                    return
                if _startup_tracker is not None:
                    _startup_tracker.on_window_activated(
                        wid, is_or=_is_or_or_tray(window), is_tray=False
                    )
                if not _is_or_or_tray(window):
                    if (window.get_property("iconic") or not window.get_property("shown")) and self.window_sources():
                        window.show()
                    elif window.get_property("iconic"):
                        window.set_property("iconic", False)
                activate_seq[0] += 1
                seq = activate_seq[0]
                for ss in self.window_sources():
                    try:
                        ss.send("window-metadata", wid, {"pvm-activate": seq})
                        ss.raise_window(wid, window)
                    except Exception:
                        pass
            except Exception:
                pass

        seamless.SeamlessServer._restack_window = restack_window_activate


def _patch_xsettings(mod):
    try:
        XSettingsServer = mod.XSettingsServer
        XSettingsType = mod.XSettingsType
    except AttributeError:
        return
    _set_xsettings = XSettingsServer.set_xsettings

    def set_xsettings(self, v):
        try:
            serial, values = v
            bn = b"Net/DoubleClickDistance"
            new_values = []
            found = False
            for t, n, val, s in values:
                if n == bn:
                    found = True
                    val = max(24, int(val))
                new_values.append((t, n, val, s))
            if not found:
                new_values.append((XSettingsType.Integer, bn, 24, 0))
            v = (serial, new_values)
        except Exception:
            pass
        return _set_xsettings(self, v)

    XSettingsServer.set_xsettings = set_xsettings


class _AfterImport(importlib.abc.MetaPathFinder):
    """Patches a module as it is imported: the window models need the X
    display, which the server opens only after this file has run."""

    hooks = {
        "xpra.server.base": _patch_server_base,
        "xpra.server.window.metadata": _patch_metadata,
        "xpra.x11.common": _patch_x11_common,
        "xpra.x11.wm": _patch_wm,
        "xpra.x11.subsystem.cursor": _patch_cursor,
        "xpra.x11.models.core": _patch_core_shape,
        "xpra.x11.models.window": lambda m: (_patch_frames(m), _patch_placement(m)),
        "xpra.x11.server.seamless": _patch_monitors,
        "xpra.x11.subsystem.xsettings": _patch_xsettings,
        "xpra.x11.bindings.randr": lambda m: setattr(
            m, "VFB_OUTPUT_NAME", re.compile(m.VFB_OUTPUT_NAME.pattern + r"|VNC-\d+")),
    }

    def find_spec(self, name, path, target=None):
        hook = self.hooks.get(name)
        spec = importlib.machinery.PathFinder.find_spec(name, path) if hook else None
        if spec is None:
            return None
        exec_module = spec.loader.exec_module

        def run(module):
            exec_module(module)
            hook(module)

        spec.loader.exec_module = run
        return spec


sys.meta_path.insert(0, _AfterImport())
for _mod_name, _mod_hook in _AfterImport.hooks.items():
    _loaded_mod = sys.modules.get(_mod_name)
    if _loaded_mod is not None:
        _mod_hook(_loaded_mod)


def _hold_rfb(path):
    """Keeps a client that does nothing on Xvnc's RFB socket at path,
    connecting again whenever it is not there."""

    def read(s, n):
        b = b""
        while len(b) < n:
            c = s.recv(n - len(b))
            if not c:
                raise OSError("closed")
            b += c
        return b

    missing = 0
    while True:
        try:
            if not os.path.exists(path):
                missing += 1
                if missing > 150:
                    return
            else:
                missing = 0
            with socket.socket(socket.AF_UNIX) as s:
                s.connect(path)
                read(s, 12)
                s.sendall(b"RFB 003.008\n")
                if 1 not in read(s, read(s, 1)[0]):
                    raise OSError("no security type None")
                s.sendall(b"\x01")
                if struct.unpack(">I", read(s, 4))[0] != 0:
                    raise OSError("refused")
                s.sendall(b"\x01")  # shared
                read(s, 20)
                read(s, struct.unpack(">I", read(s, 4))[0])
                # SetEncodings: raw, DesktopSize, ExtendedDesktopSize
                s.sendall(struct.pack(">BxHiii", 2, 3, 0, -223, -308))
                while s.recv(65536):
                    pass
        except OSError:
            pass
        time.sleep(0.2)


def _record_desktop_dbus(tries=[0]):
    if os.environ.get("PVM_DESKTOP") != "1":
        return False
    addr = os.environ.get("DBUS_SESSION_BUS_ADDRESS", "").strip()
    if not addr:
        tries[0] += 1
        return tries[0] < 60
    try:
        runtime = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"
        d = os.path.join(runtime, "pvm")
        os.makedirs(d, mode=0o700, exist_ok=True)
        tmp = os.path.join(d, "dbus-desktop.addr.tmp")
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            f.write(addr + "\n")
        os.replace(tmp, os.path.join(d, "dbus-desktop.addr"))
    except OSError as e:
        print(f"pvm: write desktop dbus address: {e}", file=sys.stderr)
    return False


GLib.timeout_add(500, _record_desktop_dbus)

_rfb = os.environ.pop("PVM_RFB_HOLD", "")
if _rfb:
    threading.Thread(target=_hold_rfb, args=(_rfb,), name="rfb-hold", daemon=True).start()

from xpra.scripts.main import main  # noqa: E402

sys.exit(main("xpra", ["xpra"] + sys.argv[1:]))
