# The distribution's own Firefox: Ubuntu's firefox package installs the
# snap, and Debian has firefox-esr. pvm used to pin Mozilla's deb over
# Ubuntu's package on Ubuntu; unattended-upgrades put Ubuntu's back and the
# next apt upgrade Mozilla's, so the pin goes and Ubuntu's package stays.
. /etc/os-release
echo "[pvm:step] repository"
if [ "$ID" = ubuntu ]; then
  install -d -m 0755 /usr/share/fonts /usr/local/share/fonts /var/cache/fontconfig
  if grep -qs packages.mozilla.org /etc/apt/preferences.d/mozilla; then
    rm -f /etc/apt/preferences.d/mozilla /etc/apt/sources.list.d/mozilla.sources \
      /etc/apt/keyrings/mozilla.asc /etc/apt/keyrings/packages.mozilla.org.asc
    $apt update
  fi
  # Ubuntu's package, which has the higher epoch, replaces Mozilla's
  case "$(dpkg-query -W -f '${Version}' firefox 2>/dev/null)" in
    "" | *snap*) ;;
    *) $apt install -y firefox ;;
  esac
fi
if [ ! -x "/usr/bin/firefox" ]; then
  echo "[pvm:step] download"
  if [ "$ID" = ubuntu ]; then
    $apt install -y firefox
  else
    $apt install -y --download-only firefox-esr
    echo "[pvm:step] install"
    $apt install -y firefox-esr
  fi
else
  echo "[pvm:skip] download"
fi
echo "[pvm:step] install"
if [ "$ID" = ubuntu ]; then
  # the content snaps Firefox needs, which snapd does not retry
  snap_content firefox
  snap connect firefox:u2f-devices 2>/dev/null || true
  if [ -d /usr/share/fonts ] && [ -f /var/lib/snapd/mount/snap.firefox.fstab ] &&
    { ! grep -qs '/var/lib/snapd/hostfs/usr/share/fonts ' /var/lib/snapd/mount/snap.firefox.fstab ||
      ! grep -qs '/var/lib/snapd/hostfs/var/cache/fontconfig ' /var/lib/snapd/mount/snap.firefox.fstab; }; then
    install -d -m 0755 /usr/share/fonts /usr/local/share/fonts /var/cache/fontconfig
    if command -v fc-cache >/dev/null 2>&1; then fc-cache -f || true; fi
    snap disconnect firefox:desktop 2>/dev/null || true
    /usr/lib/snapd/snap-discard-ns firefox 2>/dev/null || true
    snap connect firefox:desktop
    rm -rf /var/snap/firefox/common/fontconfig
    home_f=$(getent passwd "$PVM_USER" | cut -d: -f6)
    if [ -n "$home_f" ]; then
      rm -rf "$home_f/snap/firefox/common/.cache/fontconfig" \
        "$home_f/snap/firefox/current/.cache/fontconfig" \
        "$home_f/snap/firefox/current/.config/fontconfig/fonts.conf" \
        "$home_f/snap/firefox/current/.last_revision"
    fi
  fi
  # /usr/bin/firefox calls xdg-settings; without it Firefox still starts,
  # after a "not found" line
  if ! command -v xdg-settings >/dev/null; then
    { $apt update && $apt install -y xdg-utils; } ||
      echo "warning: could not install xdg-utils; Firefox works without it, but prints xdg-settings: not found" >&2
  fi
  # On its first start the snap copies the profiles in ~/.mozilla/firefox,
  # but Mozilla's deb keeps newer ones in ~/.config/mozilla/firefox: copy
  # those the same way, into a snap that has no profiles yet
  home=$(getent passwd "$PVM_USER" | cut -d: -f6)
  if [ -f "$home/.config/mozilla/firefox/profiles.ini" ] && [ ! -e "$home/.mozilla/firefox" ] &&
    [ ! -e "$home/snap/firefox/common/.mozilla" ]; then
    runuser -u "$PVM_USER" -- sh -c '
      mkdir -p "$2" && cp -R "$1" "$2/" &&
      find "$2/firefox" \( -name pkcs11.txt -o -name extensions.json \) -exec sed -i "s#$1#$2/firefox#g" {} + &&
      python3 /snap/firefox/current/patch-default-profile.py "$2/firefox/profiles.ini"' \
      sh "$home/.config/mozilla/firefox" "$home/snap/firefox/common/.mozilla"
    echo "copied the Firefox profiles in ~/.config/mozilla/firefox into the snap"
  fi
fi
# Firefox touch-caret and software WebRender policies (hardware WebRender
# breaks on virgl OpenGL 2.1 when Mesa overrides leak from Chromium apps).
python3 -c '
import json, os, shutil
prefs = {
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
    if os.path.exists(pfile):
        try:
            with open(pfile, "r", encoding="utf-8") as f:
                loaded = json.load(f)
            if isinstance(loaded, dict):
                data = loaded
        except (OSError, ValueError):
            data = {}
    policies = data.get("policies")
    if not isinstance(policies, dict):
        policies = {}
    existing_prefs = policies.get("Preferences")
    if not isinstance(existing_prefs, dict):
        existing_prefs = {}
    existing_prefs.update(prefs)
    policies["Preferences"] = existing_prefs
    data["policies"] = policies
    want = json.dumps(data, indent=2) + "\n"
    cur = None
    try:
        with open(pfile, "r", encoding="utf-8") as f:
            cur = f.read()
    except OSError:
        pass
    if cur == want:
        continue
    os.makedirs(pdir, mode=0o755, exist_ok=True)
    tmp = pfile + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        f.write(want)
    os.chmod(tmp, 0o644)
    os.replace(tmp, pfile)
'
# as the VM user: a snap run by root writes into /root/snap
runuser -u "$PVM_USER" -- firefox --version
