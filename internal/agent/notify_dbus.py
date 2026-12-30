# notify_dbus.py: serves org.freedesktop.Notifications on the VM user's
# session bus, writes one JSON line per notification to stdout, and accepts
# JSON activation commands on stdin to emit ActionInvoked("default") and
# raise/focus the matching X11 window. Exits when stdin closes (the host
# ended the pvm.stream connection) or when bus ownership is lost.
import json
import os
import re
import subprocess
import sys
import time

from gi.repository import Gio, GLib

IFACE_XML = """
<node>
  <interface name="org.freedesktop.Notifications">
    <method name="GetCapabilities">
      <arg direction="out" type="as" name="capabilities"/>
    </method>
    <method name="GetServerInformation">
      <arg direction="out" type="s" name="name"/>
      <arg direction="out" type="s" name="vendor"/>
      <arg direction="out" type="s" name="version"/>
      <arg direction="out" type="s" name="spec_version"/>
    </method>
    <method name="Notify">
      <arg direction="in" type="s" name="app_name"/>
      <arg direction="in" type="u" name="replaces_id"/>
      <arg direction="in" type="s" name="app_icon"/>
      <arg direction="in" type="s" name="summary"/>
      <arg direction="in" type="s" name="body"/>
      <arg direction="in" type="as" name="actions"/>
      <arg direction="in" type="a{sv}" name="hints"/>
      <arg direction="in" type="i" name="expire_timeout"/>
      <arg direction="out" type="u" name="id"/>
    </method>
    <method name="CloseNotification">
      <arg direction="in" type="u" name="id"/>
    </method>
    <signal name="NotificationClosed">
      <arg type="u" name="id"/>
      <arg type="u" name="reason"/>
    </signal>
    <signal name="ActionInvoked">
      <arg type="u" name="id"/>
      <arg type="s" name="action_key"/>
    </signal>
  </interface>
</node>
"""

MAX_RECORDS = 256
MAX_STDIN_LINE = 16384

display = sys.argv[1] if len(sys.argv) > 1 else ":100"
runtime = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"


def connect_bus():
    if display == ":101":
        addr_path = os.path.join(runtime, "pvm", "dbus-desktop.addr")
        for _ in range(25):
            try:
                with open(addr_path, "r", encoding="utf-8") as f:
                    addr = f.read().strip()
                if addr:
                    return Gio.DBusConnection.new_for_address_sync(
                        addr,
                        Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT | Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION,
                        None,
                        None,
                    )
            except Exception:
                pass
            time.sleep(0.2)
        return Gio.bus_get_sync(Gio.BusType.SESSION, None)

    # On seamless :100, stop xfce4-notifyd if active so it does not draw
    # floating X11 popups or refuse name replacement.
    try:
        subprocess.run(["systemctl", "--user", "stop", "xfce4-notifyd.service"],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=3, check=False)
    except Exception:
        pass
    try:
        subprocess.run(["pkill", "-u", str(os.getuid()), "-x", "xfce4-notifyd"],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=3, check=False)
    except Exception:
        pass

    bus_path = os.path.join(runtime, "bus")
    if os.path.exists(bus_path):
        return Gio.DBusConnection.new_for_address_sync(
            f"unix:path={bus_path}",
            Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT | Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION,
            None,
            None,
        )
    return Gio.bus_get_sync(Gio.BusType.SESSION, None)


def cap(s):
    if not isinstance(s, str):
        return ""
    return s[:512]


def x11_env():
    env = os.environ.copy()
    env["DISPLAY"] = display
    return env


def get_active_xid():
    try:
        out = subprocess.check_output(
            ["xprop", "-root", "_NET_ACTIVE_WINDOW"],
            env=x11_env(),
            stderr=subprocess.DEVNULL,
            timeout=1.0,
        ).decode("utf-8", "ignore")
        m = re.search(r"=\s*(0x[0-9a-fA-F]+|\d+)", out)
        if m:
            val = m.group(1)
            return int(val, 16) if val.startswith("0x") else int(val, 10)
    except Exception:
        pass
    return 0


def parse_wmctrl_lpx(text):
    wins = []
    for line in text.splitlines():
        parts = line.split(None, 4)
        if len(parts) < 5:
            continue
        xid_hex, _desk, pid_s, wm_class, rest = parts
        try:
            xid_int = int(xid_hex, 16)
            pid_int = int(pid_s)
        except ValueError:
            continue
        # wmctrl -lpx format: <xid> <desk> <pid> <wm_class> <client_host> <title>
        rest_parts = rest.split(None, 1)
        title = rest_parts[1] if len(rest_parts) == 2 else ""
        wins.append((xid_int, xid_hex, pid_int, wm_class, title))
    return wins


def list_x11_windows():
    try:
        out = subprocess.check_output(
            ["wmctrl", "-lpx"],
            env=x11_env(),
            stderr=subprocess.DEVNULL,
            timeout=1.5,
        ).decode("utf-8", "ignore")
        return parse_wmctrl_lpx(out)
    except Exception:
        return []


def read_window_title(xid_hex, fallback):
    try:
        out = subprocess.check_output(
            ["xprop", "-id", xid_hex, "_NET_WM_NAME", "WM_NAME"],
            env=x11_env(),
            stderr=subprocess.DEVNULL,
            timeout=1.0,
        ).decode("utf-8", "ignore")
        for key in ("_NET_WM_NAME", "WM_NAME"):
            for line in out.splitlines():
                if line.startswith(key) and "=" in line:
                    val = line.split("=", 1)[1].strip()
                    if val.startswith('"') and val.endswith('"') and len(val) >= 2:
                        return val[1:-1]
    except Exception:
        pass
    return fallback


def pid_ancestors(pid):
    anc = set()
    cur = int(pid or 0)
    for _ in range(12):
        if cur <= 2 or cur in anc:
            break
        try:
            with open(f"/proc/{cur}/comm", "r", encoding="utf-8", errors="ignore") as f:
                if f.read().strip() == "systemd":
                    break
            anc.add(cur)
            with open(f"/proc/{cur}/stat", "r", encoding="utf-8", errors="ignore") as f:
                stat_text = f.read()
            rp = stat_text.rfind(")")
            if rp < 0:
                break
            fields = stat_text[rp + 2:].split()
            if len(fields) < 2:
                break
            cur = int(fields[1])
        except Exception:
            break
    return anc


def desktop_entry_tokens(entry):
    if not entry:
        return []
    s = entry.strip().lower()
    if s.endswith(".desktop"):
        s = s[:-8]
    toks = [t for t in re.split(r"[_.\-]+", s) if len(t) >= 2]
    if s and s not in toks:
        toks.insert(0, s)
    return toks


def pick_target_window(wins, rec, prev_active, cur_active, ancestors_fn=pid_ancestors):
    if not wins:
        return None
    if cur_active and cur_active != prev_active:
        for w in wins:
            if w[0] == cur_active:
                return w

    rec_xid = int(rec.get("window_xid") or 0)
    rec_pid = int(rec.get("pid") or 0)
    rec_anc = ancestors_fn(rec_pid) if rec_pid > 0 else set()
    entry_toks = desktop_entry_tokens(rec.get("desktop_entry") or "")
    app_l = (rec.get("app") or "").strip().lower()

    best = None
    best_score = 0
    best_active = False
    for w in wins:
        xid_int, _xid_hex, win_pid, wm_class, title = w
        wm_l = (wm_class or "").lower()
        title_l = (title or "").lower()
        score = 0
        if rec_xid > 0 and xid_int == rec_xid:
            score = 100
        elif rec_pid > 0 and win_pid == rec_pid:
            score = 90
        elif rec_anc and win_pid > 0 and (ancestors_fn(win_pid) & rec_anc):
            score = 80
        elif entry_toks and any(tok in wm_l for tok in entry_toks):
            score = 70
        elif len(app_l) >= 2 and (app_l in wm_l or app_l in title_l):
            score = 60

        if score <= 0:
            continue
        is_cur = (xid_int == cur_active)
        if score > best_score or (score == best_score and (is_cur or not best_active)):
            best = w
            best_score = score
            best_active = is_cur
    return best


def write_json_line(obj):
    sys.stdout.write(json.dumps(obj, ensure_ascii=False) + "\n")
    sys.stdout.flush()


def get_sender_pid(conn, sender):
    if not sender:
        return 0
    try:
        res = conn.call_sync(
            "org.freedesktop.DBus",
            "/org/freedesktop/DBus",
            "org.freedesktop.DBus",
            "GetConnectionUnixProcessID",
            GLib.Variant("(s)", (sender,)),
            GLib.VariantType("(u)"),
            Gio.DBusCallFlags.NONE,
            200,
            None,
        )
        return int(res.unpack()[0])
    except Exception:
        return 0


def store_record(records, nid, rec):
    if nid in records:
        records.pop(nid, None)
    records[nid] = rec
    while len(records) > MAX_RECORDS:
        oldest = next(iter(records))
        records.pop(oldest, None)


def main():
    next_id = 0
    records = {}
    stdin_buf = bytearray()
    loop = GLib.MainLoop()
    bus = connect_bus()
    node_info = Gio.DBusNodeInfo.new_for_xml(IFACE_XML)
    iface_info = node_info.interfaces[0]

    def on_method_call(conn, sender, _obj_path, _iface_name, method_name, params, invocation):
        nonlocal next_id
        if method_name == "GetCapabilities":
            invocation.return_value(GLib.Variant("(as)", (["actions", "body"],)))
            return
        if method_name == "GetServerInformation":
            invocation.return_value(GLib.Variant("(ssss)", ("pvm", "pvm", "1.0", "1.2")))
            return
        if method_name == "Notify":
            app_name, replaces_id, _icon, summary, body, actions, hints, _timeout = params.unpack()
            if replaces_id and replaces_id > 0:
                nid = int(replaces_id)
            else:
                next_id = (next_id % 0x7FFFFFFE) + 1
                nid = next_id
            desktop_entry = ""
            window_xid = 0
            if isinstance(hints, dict):
                de = hints.get("desktop-entry")
                if isinstance(de, str):
                    desktop_entry = cap(de)
                wx = hints.get("window-xid")
                if isinstance(wx, int) and wx > 0:
                    window_xid = int(wx)
            has_default = False
            if isinstance(actions, (list, tuple)):
                has_default = "default" in actions[0::2]
            sender_pid = get_sender_pid(conn, sender)
            store_record(records, nid, {
                "sender": sender or "",
                "pid": sender_pid,
                "app": cap(app_name),
                "desktop_entry": desktop_entry,
                "window_xid": window_xid,
                "has_default": has_default,
            })
            payload = {
                "id": nid,
                "app": cap(app_name),
                "summary": cap(summary),
                "body": cap(body),
            }
            try:
                write_json_line(payload)
            except BrokenPipeError:
                loop.quit()
            invocation.return_value(GLib.Variant("(u)", (nid,)))
            return
        if method_name == "CloseNotification":
            (nid,) = params.unpack()
            records.pop(int(nid), None)
            try:
                conn.emit_signal(None, "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
                                 "NotificationClosed", GLib.Variant("(uu)", (int(nid), 3)))
            except Exception:
                pass
            invocation.return_value(None)
            return

    def finish_activate(nid, rec, prev_active, req_id):
        wins = list_x11_windows()
        cur_active = get_active_xid()
        target = pick_target_window(wins, rec, prev_active, cur_active)
        target_xid = 0
        latest_title = ""
        if target is not None:
            target_xid, xid_hex, _pid, _wm_class, title = target
            env = x11_env()
            try:
                subprocess.run(["wmctrl", "-i", "-a", xid_hex],
                               env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=1.5, check=False)
            except Exception:
                pass
            try:
                subprocess.run(["xdotool", "windowactivate", xid_hex],
                               env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=1.5, check=False)
            except Exception:
                pass
            latest_title = read_window_title(xid_hex, title)
        try:
            write_json_line({
                "event": "activated",
                "id": int(nid),
                "req_id": cap(req_id),
                "xid": int(target_xid),
                "title": cap(latest_title),
                "app": cap(rec.get("app", "")),
            })
        except BrokenPipeError:
            loop.quit()
        return False

    def handle_command(raw_line):
        try:
            msg = json.loads(raw_line.decode("utf-8", "ignore"))
        except Exception:
            return
        if not isinstance(msg, dict):
            return
        if msg.get("type") != "activate":
            return
        nid = msg.get("id")
        if not isinstance(nid, int) or isinstance(nid, bool) or nid <= 0:
            return
        req_id = cap(msg.get("req_id", ""))
        fallback_app = cap(msg.get("app", ""))
        prev_active = get_active_xid()
        rec = records.get(nid)
        if rec is None:
            rec = {
                "pid": 0,
                "app": fallback_app,
                "desktop_entry": "",
                "window_xid": 0,
                "has_default": False,
            }
        try:
            bus.emit_signal(None, "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
                            "ActionInvoked", GLib.Variant("(us)", (int(nid), "default")))
        except Exception:
            pass
        try:
            bus.emit_signal(None, "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
                            "NotificationClosed", GLib.Variant("(uu)", (int(nid), 2)))
        except Exception:
            pass
        delay_ms = 90 if rec.get("has_default") else 10
        GLib.timeout_add(delay_ms, finish_activate, nid, rec, prev_active, req_id)

    reg_id = bus.register_object("/org/freedesktop/Notifications", iface_info, on_method_call, None, None)

    def on_name_lost(_conn, _name):
        loop.quit()

    owner_id = Gio.bus_own_name_on_connection(
        bus,
        "org.freedesktop.Notifications",
        Gio.BusNameOwnerFlags.ALLOW_REPLACEMENT | Gio.BusNameOwnerFlags.REPLACE,
        None,
        on_name_lost,
    )

    def on_stdin(_fd, cond):
        if cond & (GLib.IOCondition.HUP | GLib.IOCondition.ERR | GLib.IOCondition.NVAL):
            loop.quit()
            return False
        try:
            data = os.read(0, 4096)
            if not data:
                loop.quit()
                return False
        except OSError:
            loop.quit()
            return False
        stdin_buf.extend(data)
        while True:
            nl = stdin_buf.find(b"\n")
            if nl < 0:
                if len(stdin_buf) > MAX_STDIN_LINE:
                    stdin_buf.clear()
                break
            line = bytes(stdin_buf[:nl])
            del stdin_buf[:nl + 1]
            if line:
                handle_command(line)
        return True

    GLib.io_add_watch(0, GLib.IOCondition.IN | GLib.IOCondition.HUP | GLib.IOCondition.ERR, on_stdin)

    try:
        loop.run()
    finally:
        Gio.bus_unown_name(owner_id)
        bus.unregister_object(reg_id)


if __name__ == "__main__":
    main()
