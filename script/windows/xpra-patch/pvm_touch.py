# pvm_touch.py: Windows WM_POINTER touchscreen support for Xpra 6.5.x windows.
#
# Stock Xpra 6.5.5 on Windows does not handle WM_POINTER* or touch events, so
# finger drags fall through DefWindowProcW into legacy mouse selection/drag.
# This module intercepts client-area PT_TOUCH messages (leaving mouse,
# touchpad, stylus PT_PEN, and non-client titlebar/resize chrome untouched)
# and translates them into natural scrolling, kinetic inertia, hold-to-drag,
# right-click, two-finger pinch-zoom, and optional Windows touch keyboard
# invocation when an editable input context confirms focus via "pvm-ime".
#
# TouchController is pure Python with no Win32 or GTK dependency so it can be
# unit tested deterministically on both Windows and Linux.
import math
import os
import struct
import sys
import zlib
from time import monotonic

VALID_MODES = ("scroll", "mouse", "off")

WM_MOUSEMOVE = 0x0200
WM_LBUTTONDOWN = 0x0201
WM_LBUTTONUP = 0x0202
WM_RBUTTONDOWN = 0x0204
WM_RBUTTONUP = 0x0205
TOUCH_EXTRA_MASK = 0xFFFFFF80
TOUCH_EXTRA_SIG = 0xFF515780

HWND_TOP = 0
HWND_BOTTOM = 1
HWND_TOPMOST = -1
HWND_NOTOPMOST = -2
SWP_NOSIZE = 0x0001
SWP_NOMOVE = 0x0002
SWP_NOZORDER = 0x0004
SWP_NOACTIVATE = 0x0010
SWP_NOOWNERZORDER = 0x0200

WS_EX_TRANSPARENT = 0x00000020
WS_EX_LAYERED = 0x00080000
WS_EX_NOACTIVATE = 0x08000000

HTCLIENT = 1
HTCAPTION = 2
HTSYSMENU = 3
HTMENU = 5
HTMINBUTTON = 8
HTMAXBUTTON = 9
HTLEFT = 10
HTRIGHT = 11
HTBOTTOM = 15
HTBOTTOMLEFT = 16
HTBOTTOMRIGHT = 17
HTCLOSE = 20

_TITLEBAR_HT = frozenset((HTCAPTION, HTSYSMENU, HTMENU, HTMINBUTTON, HTMAXBUTTON, HTCLOSE))

_ARROW_CURSOR_NAMES = frozenset(("default", "left_ptr", "arrow", "top_left_arrow"))
_PROGRESS_CURSOR_NAMES = frozenset(("progress", "left_ptr_watch"))


def normalize_cursor_frame(rgba, w, h, xhot, yhot, target_w, target_h, xscale=1.0, yscale=1.0):
    """Scale and fit/pad a straight RGBA cursor frame to (target_w, target_h).

    Matches Xpra client_base.make_cursor geometry normalization: apply
    xscale/yscale, downscale proportionally if larger than target, or paste at
    (0, 0) on a transparent canvas if smaller.
    """
    w = int(w)
    h = int(h)
    tw = max(1, int(target_w))
    th = max(1, int(target_h))
    xhot = int(xhot)
    yhot = int(yhot)
    if w <= 0 or h <= 0 or len(rgba) < w * h * 4:
        return (bytes(tw * th * 4), tw, th, 0, 0)
    xs = max(0.01, float(xscale or 1.0))
    ys = max(0.01, float(yscale or 1.0))
    if w == tw and h == th and abs(xs - 1.0) < 1e-6 and abs(ys - 1.0) < 1e-6:
        return (bytes(rgba[: w * h * 4]), tw, th, max(0, min(xhot, tw - 1)), max(0, min(yhot, th - 1)))

    scaled_w = max(1, int(round(w * xs)))
    scaled_h = max(1, int(round(h * ys)))
    fit = min(1.0, tw / float(scaled_w), th / float(scaled_h))
    dw = max(1, min(tw, int(round(scaled_w * fit))))
    dh = max(1, min(th, int(round(scaled_h * fit))))
    nxhot = max(0, min(dw - 1, int(round(xhot * xs * fit))))
    nyhot = max(0, min(dh - 1, int(round(yhot * ys * fit))))

    src = memoryview(rgba)
    out = bytearray(tw * th * 4)
    if dw == w and dh == h:
        row_bytes = w * 4
        for y in range(h):
            si = y * row_bytes
            di = y * tw * 4
            out[di : di + row_bytes] = src[si : si + row_bytes]
        return (bytes(out), tw, th, nxhot, nyhot)

    # Bilinear resample weighted by alpha to avoid dark fringes on edges.
    for dy in range(dh):
        sy = (dy + 0.5) * (h / float(dh)) - 0.5
        y0 = max(0, min(h - 1, int(math.floor(sy))))
        y1 = min(h - 1, y0 + 1)
        fy = max(0.0, min(1.0, sy - y0))
        row0 = y0 * w * 4
        row1 = y1 * w * 4
        drow = dy * tw * 4
        for dx in range(dw):
            sx = (dx + 0.5) * (w / float(dw)) - 0.5
            x0 = max(0, min(w - 1, int(math.floor(sx))))
            x1 = min(w - 1, x0 + 1)
            fx = max(0.0, min(1.0, sx - x0))

            w00 = (1.0 - fx) * (1.0 - fy)
            w10 = fx * (1.0 - fy)
            w01 = (1.0 - fx) * fy
            w11 = fx * fy

            i00 = row0 + x0 * 4
            i10 = row0 + x1 * 4
            i01 = row1 + x0 * 4
            i11 = row1 + x1 * 4

            a00, a10, a01, a11 = src[i00 + 3], src[i10 + 3], src[i01 + 3], src[i11 + 3]
            a_sum = a00 * w00 + a10 * w10 + a01 * w01 + a11 * w11
            di = drow + dx * 4
            if a_sum <= 0.0:
                continue
            r_sum = src[i00] * a00 * w00 + src[i10] * a10 * w10 + src[i01] * a01 * w01 + src[i11] * a11 * w11
            g_sum = src[i00 + 1] * a00 * w00 + src[i10 + 1] * a10 * w10 + src[i01 + 1] * a01 * w01 + src[i11 + 1] * a11 * w11
            b_sum = src[i00 + 2] * a00 * w00 + src[i10 + 2] * a10 * w10 + src[i01 + 2] * a01 * w01 + src[i11 + 2] * a11 * w11
            out[di] = min(255, int(round(r_sum / a_sum)))
            out[di + 1] = min(255, int(round(g_sum / a_sum)))
            out[di + 2] = min(255, int(round(b_sum / a_sum)))
            out[di + 3] = min(255, int(round(a_sum)))
    return (bytes(out), tw, th, nxhot, nyhot)


def build_cur_bytes(rgba, w, h, xhot, yhot):
    """Build a Windows .cur resource (ICONDIR + 32-bpp bottom-up BGRA DIB + AND mask)."""
    w = int(w)
    h = int(h)
    xhot = max(0, min(int(xhot), max(0, w - 1)))
    yhot = max(0, min(int(yhot), max(0, h - 1)))
    src = memoryview(rgba)
    xor_data = bytearray(w * h * 4)
    and_stride = ((w + 31) // 32) * 4
    and_data = bytearray(and_stride * h)

    for dy in range(h):
        sy = h - 1 - dy  # bottom-up required by CreateIconFromResourceEx
        srow = sy * w * 4
        drow = dy * w * 4
        arow = dy * and_stride
        for x in range(w):
            si = srow + x * 4
            di = drow + x * 4
            r, g, b, a = src[si], src[si + 1], src[si + 2], src[si + 3]
            xor_data[di] = b
            xor_data[di + 1] = g
            xor_data[di + 2] = r
            xor_data[di + 3] = a
            if a == 0:
                and_data[arow + (x >> 3)] |= (0x80 >> (x & 7))

    bih = struct.pack(
        "<IiiHHIIiiII",
        40,
        w,
        2 * h,  # positive double-height required by CreateIconFromResourceEx
        1,
        32,
        0,
        len(xor_data) + len(and_data),
        0,
        0,
        0,
        0,
    )
    dib = bih + bytes(xor_data) + bytes(and_data)
    icondir = struct.pack("<HHH", 0, 2, 1)
    entry = struct.pack(
        "<BBBBHHII",
        w if w < 256 else 0,
        h if h < 256 else 0,
        0,
        0,
        xhot,
        yhot,
        len(dib),
        22,
    )
    return icondir + entry + dib


def build_ani_bytes(frames_rgba, w, h, xhot, yhot, delays_ms):
    """Assemble an in-memory RIFF ACON (.ani) animated cursor from straight RGBA frames."""
    n = len(frames_rgba)
    if n == 0:
        return b""
    jiffies = [max(1, int(round(float(d if d and d > 0 else 16) * 60.0 / 1000.0))) for d in delays_ms[:n]]
    while len(jiffies) < n:
        jiffies.append(jiffies[-1] if jiffies else 1)

    anih_data = struct.pack(
        "<9I",
        36,
        n,
        n,
        0,
        0,
        32,
        1,
        jiffies[0],
        0x01,  # AF_ICON
    )
    anih_chunk = b"anih" + struct.pack("<I", len(anih_data)) + anih_data
    rate_data = struct.pack(f"<{n}I", *jiffies)
    rate_chunk = b"rate" + struct.pack("<I", len(rate_data)) + rate_data

    icon_chunks = []
    for frame in frames_rgba:
        cur = build_cur_bytes(frame, w, h, xhot, yhot)
        pad = b"\x00" if (len(cur) & 1) else b""
        icon_chunks.append(b"icon" + struct.pack("<I", len(cur)) + cur + pad)
    fram_payload = b"fram" + b"".join(icon_chunks)
    fram_list = b"LIST" + struct.pack("<I", len(fram_payload)) + fram_payload

    body = b"ACON" + anih_chunk + rate_chunk + fram_list
    return b"RIFF" + struct.pack("<I", len(body)) + body


def build_env_block(base_env, overrides):
    """Build a null-terminated UTF-16-ready Windows environment block string."""
    merged = {str(k): str(v) for k, v in (base_env or {}).items()}
    for k, v in (overrides or {}).items():
        if v is None:
            merged.pop(str(k), None)
        else:
            merged[str(k)] = str(v)
    items = [f"{k}={v}" for k, v in sorted(merged.items(), key=lambda kv: kv[0].upper())]
    return "\x00".join(items) + "\x00\x00"


def extract_cursor_name(cursor_data):
    """Safely extract the lowercase stripped cursor name from cursor_data[9]."""
    if not cursor_data or len(cursor_data) < 10:
        return ""
    raw = cursor_data[9]
    if isinstance(raw, (bytes, bytearray)):
        return raw.decode("utf-8", "ignore").strip().lower()
    if isinstance(raw, str):
        return raw.strip().lower()
    return ""


def is_explicit_progress_cursor(cursor_data):
    """Return True when cursor_data explicitly names a progress cursor."""
    return extract_cursor_name(cursor_data) in _PROGRESS_CURSOR_NAMES


def is_busy_replaceable_cursor(cursor_data, default_cursor_data=None):
    """Return True when a busy cursor overlay may replace cursor_data.

    Named arrows and progress cursors are replaceable; interactive cursors
    (links, text carets, grabs, resize handles, crosshairs, full wait spinners)
    are preserved so hover affordances remain legible during launches.
    """
    if not cursor_data:
        return True
    name = extract_cursor_name(cursor_data)
    if name:
        return name in _ARROW_CURSOR_NAMES or name in _PROGRESS_CURSOR_NAMES
    c_serial = c_pixels = None
    if len(cursor_data) >= 10:
        c_serial, c_pixels = cursor_data[7], cursor_data[8]
    elif len(cursor_data) >= 8:
        c_serial, c_pixels = cursor_data[6], cursor_data[7]
    if default_cursor_data:
        if len(default_cursor_data) >= 10:
            d_serial, d_pixels = default_cursor_data[7], default_cursor_data[8]
        elif len(default_cursor_data) >= 8:
            d_serial, d_pixels = default_cursor_data[6], default_cursor_data[7]
        else:
            d_serial = d_pixels = None
        if d_pixels is not None and c_pixels is not None and c_pixels == d_pixels:
            return True
        if d_serial is not None and c_serial is not None and c_serial == d_serial:
            return True
    if len(cursor_data) >= 7:
        w, h, xhot, yhot = int(cursor_data[3]), int(cursor_data[4]), int(cursor_data[5]), int(cursor_data[6])
        if c_serial == 1 and w == 16 and h == 16 and xhot in (7, 8) and yhot in (7, 8):
            return True
        return w > 0 and h > 0 and 0 <= xhot <= max(3, w // 3) and 0 <= yhot <= max(3, h // 3)
    return True


class SlateModeCache:
    """Caches GetSystemMetrics(SM_CONVERTIBLESLATEMODE) for ttl_s seconds."""

    def __init__(self, getter, ttl_s=1.0, clock=monotonic):
        self._getter = getter
        self._ttl_s = float(ttl_s)
        self._clock = clock
        self._value = None
        self._fetched_at = 0.0

    def get(self):
        now = self._clock()
        if self._value is None or (now - self._fetched_at) >= self._ttl_s:
            self._value = int(self._getter())
            self._fetched_at = now
        return self._value

    def is_slate_mode(self):
        return self.get() == 0


def should_check_nchittest_corners(orig_ht, is_touch_ctx):
    """Fast-path filter for WM_NCHITTEST: skip DWM/client-rect/DPI lookups
    for non-touch HTCLIENT hits while preserving outer-border corner widening
    and touch/slate-mode inner-corner grips."""
    if orig_ht == HTCLIENT:
        return bool(is_touch_ctx)
    return orig_ht in (HTLEFT, HTRIGHT, HTBOTTOM)


def remap_corner_nchittest(orig_ht, sx, sy, ext_rect, client_rect, dpi_scale=1.0, is_touch_context=False):
    """Widen bottom-right and bottom-left 2D resize hit zones for touch input.

    Along outer non-client borders, widen the diagonal corner span so finger
    drags near a corner trigger HTBOTTOMRIGHT/HTBOTTOMLEFT instead of single-axis
    HTRIGHT/HTLEFT/HTBOTTOM. When in touch/tablet context and a window sits flush
    against the taskbar, also map a small diagonal triangle inside the bottom
    client corners so 2D touch resize stays reachable.
    """
    sc = max(0.5, float(dpi_scale or 1.0))
    border_span = max(16, int(round(32.0 * sc)))
    if ext_rect and len(ext_rect) >= 4:
        el, _et, er, eb = (int(v) for v in ext_rect[:4])
        if orig_ht in (HTRIGHT, HTBOTTOM) and sx >= (er - border_span) and sy >= (eb - border_span):
            return HTBOTTOMRIGHT
        if orig_ht in (HTLEFT, HTBOTTOM) and sx <= (el + border_span) and sy >= (eb - border_span):
            return HTBOTTOMLEFT
    if is_touch_context and orig_ht == HTCLIENT and client_rect and len(client_rect) >= 4:
        cl, ct, cr, cb = (int(v) for v in client_rect[:4])
        if cr > cl and cb > ct:
            grip = max(12, int(round(20.0 * sc)))
            diag = max(16, int(round(26.0 * sc)))
            dx_r = cr - sx
            dy_b = cb - sy
            if 0 <= dx_r <= grip and 0 <= dy_b <= grip and (dx_r + dy_b) <= diag:
                return HTBOTTOMRIGHT
            dx_l = sx - cl
            if 0 <= dx_l <= grip and 0 <= dy_b <= grip and (dx_l + dy_b) <= diag:
                return HTBOTTOMLEFT
    return orig_ht


def compute_pass_input_exstyle(ex, passthru, uses_ulw, orig_layered, previously_applied):
    """Compute (new_ex, need_lwa_alpha, next_applied) for pvm-pass-input.

    GDK-Win32 draws has-alpha=True windows via UpdateLayeredWindow (ULW).
    Calling SetLayeredWindowAttributes on a ULW window permanently breaks all
    subsequent UpdateLayeredWindow calls, making the popup invisible.
    """
    cur = int(ex)
    if passthru:
        new_ex = cur | WS_EX_LAYERED | WS_EX_TRANSPARENT | WS_EX_NOACTIVATE
        need_lwa = (not bool(uses_ulw)) and not bool(cur & WS_EX_LAYERED)
        return (new_ex, need_lwa, True)
    if not previously_applied:
        return (cur, False, False)
    new_ex = cur & ~WS_EX_TRANSPARENT
    if (not bool(uses_ulw)) and (not bool(orig_layered)):
        new_ex &= ~WS_EX_LAYERED
    return (new_ex, False, False)


def _normalize_insert_after(val):
    if val is None:
        return 0
    v = int(val)
    if v in (0xFFFFFFFF, 0xFFFFFFFFFFFFFFFF):
        return -1
    if v in (0xFFFFFFFE, 0xFFFFFFFFFFFFFFFE):
        return -2
    return v


def compute_popup_insert_after(popup_hwnd, anchor_hwnd, z_above_chain, popup_is_topmost, owner_keep_above):
    """Compute (hwnd_insert_after, need_demote_first) for an override-redirect
    popup window so it sits above its owner PVM window (and any sibling popups
    of that owner) while remaining covered by any visible non-topmost host
    window placed above that PVM window.

    z_above_chain yields (hwnd, is_visible, is_topmost, belongs_to_owner)
    walking upward (GW_HWNDPREV) from anchor_hwnd.
    """
    if owner_keep_above:
        return (HWND_TOPMOST, False)
    if not anchor_hwnd:
        return (HWND_NOTOPMOST if popup_is_topmost else None, False)
    for cur_hwnd, is_visible, is_topmost, belongs_to_owner in z_above_chain:
        if not cur_hwnd or cur_hwnd == popup_hwnd or belongs_to_owner:
            continue
        if is_topmost:
            break
        if is_visible:
            return (int(cur_hwnd), bool(popup_is_topmost))
    return (HWND_NOTOPMOST if popup_is_topmost else HWND_TOP, False)


def rewrite_popup_windowpos(hwnd_insert_after, flags, target_insert_after, popup_is_topmost, owner_keep_above):
    """Rewrite (hwndInsertAfter, flags) for WM_WINDOWPOSCHANGING on an
    override-redirect popup window so GDK-Win32 cannot re-promote it to global
    HWND_TOPMOST above host applications unless its owner is keep-above."""
    ins = _normalize_insert_after(hwnd_insert_after)
    new_flags = int(flags) | SWP_NOACTIVATE | SWP_NOOWNERZORDER
    if owner_keep_above or (new_flags & SWP_NOZORDER):
        return (ins, new_flags)
    if target_insert_after is None:
        if ins == HWND_TOPMOST:
            return (HWND_NOTOPMOST, new_flags)
        return (ins, new_flags)
    if ins == HWND_TOPMOST:
        if popup_is_topmost and target_insert_after > 0:
            return (HWND_NOTOPMOST, new_flags)
        return (int(target_insert_after), new_flags)
    if ins == HWND_TOP and target_insert_after > 0:
        return (int(target_insert_after), new_flags)
    return (ins, new_flags)


def _extract_hint_pair(hints, key):
    if not hints:
        return None
    val = None
    if hasattr(hints, "intpair"):
        try:
            val = hints.intpair(key, None)
        except Exception:
            val = None
    if val is None and hasattr(hints, "get"):
        val = hints.get(key)
    if val and len(val) >= 2:
        try:
            return (int(val[0]), int(val[1]))
        except (TypeError, ValueError):
            return None
    return None


def is_window_auto_clampable(
    is_or=False,
    is_tray=False,
    fullscreen=False,
    maximized=False,
    iconified=False,
    gtk_resizable=True,
    size_constraints=None,
    metadata=None,
):
    """Return True when a guest window is a normal resizable top-level window
    that should automatically shrink when larger than the host workarea."""
    if is_or or is_tray or fullscreen or maximized or iconified or not gtk_resizable:
        return False
    if metadata is not None:
        if hasattr(metadata, "boolget"):
            if not metadata.boolget("resizable", True):
                return False
        elif isinstance(metadata, dict) and metadata.get("resizable") is False:
            return False
    if size_constraints:
        if hasattr(size_constraints, "boolget"):
            if not size_constraints.boolget("resizable", True):
                return False
        elif isinstance(size_constraints, dict) and size_constraints.get("resizable") is False:
            return False
        mins = _extract_hint_pair(size_constraints, "minimum-size")
        maxs = _extract_hint_pair(size_constraints, "maximum-size")
        if (
            mins
            and maxs
            and mins[0] > 0
            and mins[1] > 0
            and maxs[0] > 0
            and maxs[1] > 0
            and mins[0] >= maxs[0]
            and mins[1] >= maxs[1]
        ):
            return False
    return True


def clamp_window_geometry_to_workarea(
    pos,
    client_size,
    workarea,
    frame_extents=(0, 0, 0, 0),
    min_client_size=(1, 1),
    scale=1,
):
    """Clamp a resizable window's client size (and optional outer GDK position)
    to fit within a host monitor workarea.

    pos, client_size, and min_client_size are in GDK window units; workarea
    (wx, wy, ww, wh) and visible frame_extents (left, top, right, bottom) are
    in physical screen pixels. Returns (new_pos, (new_w, new_h), size_changed,
    pos_changed).
    """
    sc = max(1, int(scale or 1))
    w = max(1, int(client_size[0]))
    h = max(1, int(client_size[1]))
    wx, wy, ww, wh = (int(v) for v in workarea)
    fl, ft, fr, fb = (int(v) for v in frame_extents)
    min_w = max(1, int(min_client_size[0])) if min_client_size else 1
    min_h = max(1, int(min_client_size[1])) if min_client_size else 1

    avail_w = max(1, (ww - fl - fr) // sc)
    avail_h = max(1, (wh - ft - fb) // sc)

    new_w = max(min_w, min(w, avail_w)) if w > avail_w else w
    new_h = max(min_h, min(h, avail_h)) if h > avail_h else h
    size_changed = (new_w != w) or (new_h != h)

    if pos is None:
        return (None, (new_w, new_h), size_changed, False)

    x, y = int(pos[0]), int(pos[1])
    wx_g = wx // sc
    wy_g = wy // sc
    ww_g = max(1, ww // sc)
    wh_g = max(1, wh // sc)
    chrome_w_g = (fl + fr + sc - 1) // sc
    chrome_h_g = (ft + fb + sc - 1) // sc
    outer_w = new_w + chrome_w_g
    outer_h = new_h + chrome_h_g

    nx, ny = x, y
    if size_changed or x < wx_g or (x + outer_w) > (wx_g + ww_g):
        nx = max(wx_g, min(x, wx_g + ww_g - outer_w))
    if size_changed or y < wy_g or (y + outer_h) > (wy_g + wh_g):
        ny = max(wy_g, min(y, wy_g + wh_g - outer_h))
    pos_changed = (nx != x) or (ny != y)
    return ((nx, ny), (new_w, new_h), size_changed, pos_changed)


def is_touch_synthesized_mouse(msg, extra_info, active_touches, now_s, last_touch_s, cooldown_s=0.40):
    """Return True when a Win32 mouse message was synthesized from touch input.

    Win32 marks legacy promoted touch messages with MI_WP_SIGNATURE|0x80
    (0xFF515780), and also emits untagged WM_MOUSEMOVE messages when moving
    the cursor to a touch contact. Forwarding those as XTestFakeMotionEvent
    causes Chromium to dismiss active touch selection handles.
    """
    if (int(extra_info) & TOUCH_EXTRA_MASK) == TOUCH_EXTRA_SIG:
        return True
    if msg == WM_MOUSEMOVE:
        if active_touches > 0:
            return True
        if last_touch_s > 0.0 and (now_s - last_touch_s) < cooldown_s:
            return True
    return False


def _normalize_mode(mode):
    m = (mode or "scroll").strip().lower()
    return m if m in VALID_MODES else "scroll"


def install_client_capability_hook(cls):
    """Idempotently wrap cls.parse_server_capabilities to record pvm.touch.

    Xpra 6.5.5 passes the server hello typedict into parse_server_capabilities
    and does not keep self.server_capabilities on the client object.
    """
    if cls is None or getattr(cls, "_pvm_touch_cap_hooked", False):
        return False
    orig = getattr(cls, "parse_server_capabilities", None)
    if not callable(orig):
        return False

    def _pvm_parse_server_capabilities(self, c):
        if hasattr(c, "boolget"):
            self._pvm_server_touch = bool(c.boolget("pvm.touch", False))
        elif isinstance(c, dict):
            self._pvm_server_touch = bool(c.get("pvm.touch", False))
        return orig(self, c)

    cls.parse_server_capabilities = _pvm_parse_server_capabilities
    cls._pvm_touch_cap_hooked = True
    return True


def client_has_native_touch(client):
    if client is None:
        return False
    recorded = getattr(client, "_pvm_server_touch", None)
    if recorded is not None:
        return bool(recorded)
    caps = getattr(client, "server_capabilities", None)
    if not caps:
        return False
    if hasattr(caps, "boolget"):
        return bool(caps.boolget("pvm.touch", False))
    return bool(caps.get("pvm.touch", False))


def send_touch_packet(client, pkt):
    """Send a pvm-touch packet using PointerClient.send_positional(*pkt)."""
    if hasattr(client, "send_positional"):
        client.send_positional(*pkt)
    else:
        client.send(*pkt)


class NativeTouchForwarder:
    """Forwards client-area PT_TOUCH contacts directly to the guest X server
    as XInput 2.2 XIDirectTouch events via Xpra's 'pvm-touch' packet."""

    TAP_MAX_S = 0.350

    def __init__(
        self,
        mode="scroll",
        dpi_scale=1.0,
        double_click_time=0.5,
        double_click_dist=16.0,
        send_touch=None,
        on_touch_tap=None,
        clock=monotonic,
    ):
        self.mode = _normalize_mode(mode)
        self.dpi_scale = max(0.5, float(dpi_scale or 1.0))
        self.double_click_time = max(0.1, float(double_click_time or 0.5))
        self.double_click_dist = max(8.0, float(double_click_dist or 16.0))
        self._send_touch = send_touch or (lambda _op, _pid, _x, _y, _tap: None)
        self._on_touch_tap = on_touch_tap or (lambda _t: None)
        self._clock = clock
        self._active = {}  # pid -> [x0, y0, t0, moved, last_x, last_y, tap_x, tap_y]
        self._last_tap = None  # (time_s, x, y)

    def _slop(self):
        return 10.0 * self.dpi_scale

    def reset(self):
        self._last_tap = None
        if self._active:
            self._active.clear()
            self._send_touch(4, 0, 0.0, 0.0, False)

    def release_active(self):
        """Emit XI_TouchEnd for this forwarder's active contacts without
        sending a global reset (op=4) that would cancel touches on other
        windows."""
        if not self._active:
            return
        items = list(self._active.items())
        self._active.clear()
        for pid, st in items:
            self._send_touch(3, pid, st[4], st[5], False)

    def on_pointer_down(self, pid, x, y, now_s=None):
        if self.mode == "mouse":
            return None
        if self.mode == "off":
            self.reset()
            return 0
        if now_s is None:
            now_s = self._clock()
        tap_x, tap_y = x, y
        if self._active:
            self._last_tap = None
            for st in self._active.values():
                st[3] = True
        elif self._last_tap is not None:
            lt, lx, ly = self._last_tap
            snap_dist = max(24.0 * self.dpi_scale, self.double_click_dist)
            if (now_s - lt) <= self.double_click_time and math.hypot(x - lx, y - ly) <= snap_dist:
                tap_x, tap_y = lx, ly
        self._active[pid] = [x, y, now_s, len(self._active) > 0, x, y, tap_x, tap_y]
        self._send_touch(1, pid, tap_x, tap_y, False)
        return 0

    def on_pointer_update(self, pid, x, y, now_s=None):
        if self.mode == "mouse":
            return None
        if self.mode == "off":
            return 0
        st = self._active.get(pid)
        if st is None:
            return 0
        st[4] = x
        st[5] = y
        if not st[3]:
            # Suppress sub-slop XI_TouchUpdate jitter so GTK3 tabs (e.g. gedit)
            # do not cancel clicks or start drag-and-drop on finger roll.
            if math.hypot(x - st[0], y - st[1]) <= self._slop():
                return 0
            st[3] = True
            self._last_tap = None
            # For vertical/diagonal-vertical drags, zero the horizontal offset
            # on the breakout update so GTKScrolledWindow claims vertical
            # scrolling before GTKTextView claims horizontal drag-selection.
            if abs(y - st[1]) >= abs(x - st[0]) * 0.75:
                self._send_touch(2, pid, st[6], y, False)
                return 0
        self._send_touch(2, pid, x, y, False)
        return 0

    def on_pointer_up(self, pid, x, y, now_s=None):
        if self.mode == "mouse":
            return None
        if self.mode == "off":
            self.reset()
            return 0
        if now_s is None:
            now_s = self._clock()
        st = self._active.pop(pid, None)
        if st is None:
            return 0
        if not st[3] and math.hypot(x - st[0], y - st[1]) > self._slop():
            st[3] = True
        is_tap = (not st[3]) and ((now_s - st[2]) <= self.TAP_MAX_S)
        end_x, end_y = (x, y) if st[3] else (st[6], st[7])
        if is_tap:
            self._last_tap = (now_s, st[6], st[7])
            self._on_touch_tap(now_s)
        else:
            self._last_tap = None
        self._send_touch(3, pid, end_x, end_y, is_tap)
        return 0

    def on_capture_changed(self, pid=None, now_s=None):
        if self.mode == "mouse":
            return None
        self.reset()
        return 0


class TouchController:
    """Gesture state machine for client-area PT_TOUCH input."""

    HOLD_DRAG_S = 0.250
    HOLD_RCLICK_S = 0.550
    TWO_TAP_MAX_S = 0.250
    COAST_INTERVAL_MS = 16
    FLICK_TAU_S = 0.325
    FLICK_PAUSE_RESET_S = 0.065
    PINCH_LOG_STEP = 0.12

    def __init__(
        self,
        mode="scroll",
        dpi_scale=1.0,
        double_click_time=0.5,
        double_click_dist=16.0,
        send_click=None,
        send_button=None,
        send_motion=None,
        on_touch_tap=None,
        schedule_timer=None,
        cancel_timer=None,
        clock=monotonic,
    ):
        self.mode = _normalize_mode(mode)
        self.dpi_scale = max(0.5, float(dpi_scale or 1.0))
        self.double_click_time = max(0.1, float(double_click_time or 0.5))
        self.double_click_dist = max(8.0, float(double_click_dist or 16.0))
        self._send_click = send_click or (lambda _b, _x, _y: None)
        self._send_button = send_button or (lambda _b, _p, _x, _y, _c: None)
        self._send_motion = send_motion or (lambda _x, _y, _b1: None)
        self._on_touch_tap = on_touch_tap or (lambda _t: None)
        self._schedule_timer = schedule_timer or (lambda _ms, _fn: 0)
        self._cancel_timer = cancel_timer or (lambda _tid: None)
        self._clock = clock

        self._contacts = {}  # pid -> (x, y)
        self._primary_pid = None
        self._pair_pids = None
        self._max_contacts = 0

        # Single-finger state: IDLE, PENDING, PAN, DRAG, RCLICK_DONE, MULTI, MULTI_DRAIN
        self._state = "IDLE"
        self._t0 = 0.0
        self._x0 = 0.0
        self._y0 = 0.0
        self._tap_x = 0.0
        self._tap_y = 0.0
        self._last_x = 0.0
        self._last_y = 0.0
        self._last_t = 0.0
        self._drag_ready = False
        self._is_second_tap = False
        self._stopped_coast = False
        self._button1_down = False
        self._last_tap = None  # (time_s, x, y)

        # Scroll & kinetic flick state
        self._rem_x = 0.0
        self._rem_y = 0.0
        self._vx = 0.0
        self._vy = 0.0
        self._coast_x = 0.0
        self._coast_y = 0.0
        self._coast_last_t = 0.0

        # Two-finger state
        self._t2_start = 0.0
        self._p1_0 = (0.0, 0.0)
        self._p2_0 = (0.0, 0.0)
        self._mx0 = 0.0
        self._my0 = 0.0
        self._prev_mx = 0.0
        self._prev_my = 0.0
        self._d0 = 0.0
        self._prev_d = 0.0
        self._multi_moved = False
        self._pinching = False
        self._pinch_accum = 0.0

        # Active timer handles
        self._drag_timer = 0
        self._rclick_timer = 0
        self._coast_timer = 0

    def _slop(self):
        return 10.0 * self.dpi_scale

    def _two_tap_slop(self):
        return 12.0 * self.dpi_scale

    def _pinch_slop(self):
        return 14.0 * self.dpi_scale

    def _scroll_step(self):
        return 42.0 * self.dpi_scale

    def _flick_min_vel(self):
        return 180.0 * self.dpi_scale

    def _flick_stop_vel(self):
        return 35.0 * self.dpi_scale

    def _cancel_hold_timers(self):
        if self._drag_timer:
            tid, self._drag_timer = self._drag_timer, 0
            self._cancel_timer(tid)
        if self._rclick_timer:
            tid, self._rclick_timer = self._rclick_timer, 0
            self._cancel_timer(tid)

    def _cancel_coast_timer(self):
        if self._coast_timer:
            tid, self._coast_timer = self._coast_timer, 0
            self._cancel_timer(tid)
        self._vx = 0.0
        self._vy = 0.0

    def _emit_wheel(self, button, x, y, ctrl=False):
        self._send_button(button, True, x, y, ctrl)
        self._send_button(button, False, x, y, ctrl)

    def _emit_pan_steps(self, x, y):
        step = self._scroll_step()
        while self._rem_y <= -step:
            self._rem_y += step
            self._emit_wheel(5, x, y, False)
        while self._rem_y >= step:
            self._rem_y -= step
            self._emit_wheel(4, x, y, False)
        while self._rem_x <= -step:
            self._rem_x += step
            self._emit_wheel(7, x, y, False)
        while self._rem_x >= step:
            self._rem_x -= step
            self._emit_wheel(6, x, y, False)

    def _on_drag_ready(self):
        self._drag_timer = 0
        if self._state == "PENDING" and len(self._contacts) == 1:
            self._drag_ready = True
        return False

    def _on_right_click_hold(self):
        self._rclick_timer = 0
        if self._state == "PENDING" and len(self._contacts) == 1:
            self._cancel_hold_timers()
            self._state = "RCLICK_DONE"
            self._last_tap = None
            self._send_click(3, self._x0, self._y0)
        return False

    def _tick_coast(self):
        if not self._coast_timer:
            return False
        now = self._clock()
        dt = max(0.0, min(0.05, now - self._coast_last_t))
        self._coast_last_t = now
        if dt <= 0.0:
            return True
        decay = math.exp(-dt / self.FLICK_TAU_S)
        self._vx *= decay
        self._vy *= decay
        self._rem_x += self._vx * dt
        self._rem_y += self._vy * dt
        self._emit_pan_steps(self._coast_x, self._coast_y)
        if math.hypot(self._vx, self._vy) < self._flick_stop_vel():
            self._coast_timer = 0
            self._vx = 0.0
            self._vy = 0.0
            return False
        return True

    def _enter_multi(self, now_s):
        self._cancel_hold_timers()
        self._cancel_coast_timer()
        if self._button1_down:
            self._button1_down = False
            self._send_button(1, False, self._last_x, self._last_y, False)
        pids = list(self._contacts.keys())[:2]
        self._pair_pids = (pids[0], pids[1])
        self._p1_0 = self._contacts[pids[0]]
        self._p2_0 = self._contacts[pids[1]]
        self._mx0 = (self._p1_0[0] + self._p2_0[0]) * 0.5
        self._my0 = (self._p1_0[1] + self._p2_0[1]) * 0.5
        self._prev_mx = self._mx0
        self._prev_my = self._my0
        self._d0 = math.hypot(self._p2_0[0] - self._p1_0[0], self._p2_0[1] - self._p1_0[1])
        self._prev_d = self._d0
        self._t2_start = now_s
        self._multi_moved = False
        self._pinching = False
        self._pinch_accum = 0.0
        self._rem_x = 0.0
        self._rem_y = 0.0
        self._last_tap = None
        self._state = "MULTI"

    def _release_button1_if_down(self, x, y):
        if self._button1_down:
            self._button1_down = False
            self._send_button(1, False, x, y, False)

    def reset(self):
        self._cancel_hold_timers()
        self._cancel_coast_timer()
        self._release_button1_if_down(self._last_x, self._last_y)
        self._contacts.clear()
        self._primary_pid = None
        self._pair_pids = None
        self._max_contacts = 0
        self._state = "IDLE"
        self._drag_ready = False
        self._is_second_tap = False
        self._stopped_coast = False
        self._rem_x = 0.0
        self._rem_y = 0.0

    def on_pointer_down(self, pid, x, y, now_s=None):
        if self.mode == "mouse":
            return None
        if self.mode == "off":
            self.reset()
            return 0
        if now_s is None:
            now_s = self._clock()
        self._contacts[pid] = (x, y)
        count = len(self._contacts)
        if count > self._max_contacts:
            self._max_contacts = count

        if count == 1:
            coasting = bool(self._coast_timer)
            self._cancel_coast_timer()
            self._cancel_hold_timers()
            self._primary_pid = pid
            self._pair_pids = None
            self._max_contacts = 1
            self._t0 = now_s
            self._x0 = x
            self._y0 = y
            self._last_x = x
            self._last_y = y
            self._last_t = now_s
            self._rem_x = 0.0
            self._rem_y = 0.0
            self._drag_ready = False
            self._stopped_coast = coasting
            self._is_second_tap = False
            self._tap_x = x
            self._tap_y = y
            if not coasting and self._last_tap is not None:
                lt, lx, ly = self._last_tap
                snap_dist = max(16.0 * self.dpi_scale, self.double_click_dist)
                if (now_s - lt) <= self.double_click_time and math.hypot(x - lx, y - ly) <= snap_dist:
                    self._is_second_tap = True
                    self._tap_x = lx
                    self._tap_y = ly
            self._state = "PENDING"
            self._drag_timer = self._schedule_timer(int(self.HOLD_DRAG_S * 1000), self._on_drag_ready)
            self._rclick_timer = self._schedule_timer(int(self.HOLD_RCLICK_S * 1000), self._on_right_click_hold)
            return 0

        if count == 2:
            self._enter_multi(now_s)
            return 0

        # 3+ fingers suppress two-finger tap right-click.
        self._multi_moved = True
        return 0

    def on_pointer_update(self, pid, x, y, now_s=None):
        if self.mode == "mouse":
            return None
        if self.mode == "off":
            return 0
        if pid not in self._contacts:
            return 0
        if now_s is None:
            now_s = self._clock()
        self._contacts[pid] = (x, y)

        if self._state == "MULTI" and self._pair_pids is not None:
            p1, p2 = self._pair_pids
            if p1 in self._contacts and p2 in self._contacts:
                x1, y1 = self._contacts[p1]
                x2, y2 = self._contacts[p2]
                mx = (x1 + x2) * 0.5
                my = (y1 + y2) * 0.5
                d = math.hypot(x2 - x1, y2 - y1)
                two_slop = self._two_tap_slop()
                if (
                    math.hypot(mx - self._mx0, my - self._my0) > two_slop
                    or math.hypot(x1 - self._p1_0[0], y1 - self._p1_0[1]) > two_slop
                    or math.hypot(x2 - self._p2_0[0], y2 - self._p2_0[1]) > two_slop
                ):
                    self._multi_moved = True
                if not self._pinching and abs(d - self._d0) > self._pinch_slop():
                    self._pinching = True
                    self._multi_moved = True
                    self._prev_d = d
                if self._pinching and d > 4.0 and self._prev_d > 4.0:
                    self._pinch_accum += math.log(d / self._prev_d)
                    self._prev_d = d
                    while self._pinch_accum >= self.PINCH_LOG_STEP:
                        self._pinch_accum -= self.PINCH_LOG_STEP
                        self._emit_wheel(4, mx, my, True)
                    while self._pinch_accum <= -self.PINCH_LOG_STEP:
                        self._pinch_accum += self.PINCH_LOG_STEP
                        self._emit_wheel(5, mx, my, True)
                self._rem_x += mx - self._prev_mx
                self._rem_y += my - self._prev_my
                self._prev_mx = mx
                self._prev_my = my
                self._emit_pan_steps(mx, my)
            return 0

        if self._state == "MULTI_DRAIN" or pid != self._primary_pid:
            return 0

        if self._state == "PENDING":
            if math.hypot(x - self._x0, y - self._y0) > self._slop():
                self._cancel_hold_timers()
                if self._drag_ready or (now_s - self._t0) >= self.HOLD_DRAG_S or self._is_second_tap:
                    self._state = "DRAG"
                    self._last_tap = None
                    self._button1_down = True
                    self._last_x = x
                    self._last_y = y
                    self._last_t = now_s
                    self._send_button(1, True, self._tap_x, self._tap_y, False)
                    self._send_motion(x, y, True)
                else:
                    self._state = "PAN"
                    self._last_tap = None
                    self._rem_x = x - self._x0
                    self._rem_y = y - self._y0
                    dt = max(0.001, min(0.1, now_s - self._t0))
                    self._vx = self._rem_x / dt
                    self._vy = self._rem_y / dt
                    self._last_x = x
                    self._last_y = y
                    self._last_t = now_s
                    self._emit_pan_steps(self._x0, self._y0)
            return 0

        if self._state == "DRAG":
            self._last_x = x
            self._last_y = y
            self._last_t = now_s
            self._send_motion(x, y, True)
            return 0

        if self._state == "PAN":
            dx = x - self._last_x
            dy = y - self._last_y
            elapsed = now_s - self._last_t
            if elapsed > 0.08:
                self._vx *= 0.25
                self._vy *= 0.25
            dt = max(0.001, min(0.1, elapsed))
            inst_vx = dx / dt
            inst_vy = dy / dt
            if self._vx == 0.0 and self._vy == 0.0:
                self._vx = inst_vx
                self._vy = inst_vy
            else:
                self._vx = 0.6 * self._vx + 0.4 * inst_vx
                self._vy = 0.6 * self._vy + 0.4 * inst_vy
            self._last_x = x
            self._last_y = y
            self._last_t = now_s
            self._rem_x += dx
            self._rem_y += dy
            self._emit_pan_steps(x, y)
            return 0

        return 0

    def on_pointer_up(self, pid, x, y, now_s=None):
        if self.mode == "mouse":
            return None
        if self.mode == "off":
            self.reset()
            return 0
        if now_s is None:
            now_s = self._clock()
        self._contacts.pop(pid, None)
        remaining = len(self._contacts)

        if self._state in ("MULTI", "MULTI_DRAIN"):
            if remaining == 0:
                if (
                    self._state in ("MULTI", "MULTI_DRAIN")
                    and self._max_contacts == 2
                    and not self._multi_moved
                    and not self._pinching
                    and (now_s - self._t2_start) <= self.TWO_TAP_MAX_S
                ):
                    self._send_click(3, self._mx0, self._my0)
                self._pair_pids = None
                self._primary_pid = None
                self._max_contacts = 0
                self._state = "IDLE"
            else:
                self._state = "MULTI_DRAIN"
            return 0

        if pid != self._primary_pid:
            return 0

        self._cancel_hold_timers()
        if self._state == "DRAG":
            if x != self._last_x or y != self._last_y:
                self._send_motion(x, y, True)
            self._release_button1_if_down(x, y)
        elif self._state == "PAN":
            if (now_s - self._last_t) > self.FLICK_PAUSE_RESET_S:
                self._vx = 0.0
                self._vy = 0.0
            if math.hypot(self._vx, self._vy) >= self._flick_min_vel():
                self._coast_x = x
                self._coast_y = y
                self._coast_last_t = now_s
                self._coast_timer = self._schedule_timer(self.COAST_INTERVAL_MS, self._tick_coast)
            else:
                self._vx = 0.0
                self._vy = 0.0
        elif self._state == "PENDING":
            if not self._stopped_coast:
                self._on_touch_tap(now_s)
                self._send_click(1, self._tap_x, self._tap_y)
                self._last_tap = (now_s, self._tap_x, self._tap_y)

        self._primary_pid = None
        self._max_contacts = 0
        self._drag_ready = False
        self._is_second_tap = False
        self._stopped_coast = False
        self._state = "IDLE"
        return 0

    def on_capture_changed(self, pid=None, now_s=None):
        if self.mode == "mouse":
            return None
        self.reset()
        return 0


if sys.platform == "win32":
    import ctypes
    from ctypes import wintypes
    import winreg

    _WM_POINTERUPDATE = 0x0245
    _WM_POINTERDOWN = 0x0246
    _WM_POINTERUP = 0x0247
    _WM_POINTERACTIVATE = 0x024B
    _WM_POINTERCAPTURECHANGED = 0x024C
    _WM_MOUSEACTIVATE = 0x0021
    _WM_SETFOCUS = 0x0007
    _WM_SETTINGCHANGE = 0x001A
    _WM_SETCURSOR = 0x0020
    _WM_WINDOWPOSCHANGING = 0x0046
    _WM_NCHITTEST = 0x0084
    _WM_DISPLAYCHANGE = 0x007E
    _WM_DPICHANGED = 0x02E0
    _IDC_APPSTARTING = 32650
    _PT_TOUCH = 2
    _MA_NOACTIVATE = 3
    _PA_NOACTIVATE = 3
    _GWLP_HWNDPARENT = -8
    _GWL_STYLE = -16
    _GWL_EXSTYLE = -20
    _WS_CAPTION = 0x00C00000
    _WS_THICKFRAME = 0x00040000
    _WS_SYSMENU = 0x00080000
    _WS_EX_TOPMOST = 0x00000008
    _WS_EX_TRANSPARENT = WS_EX_TRANSPARENT
    _WS_EX_LAYERED = WS_EX_LAYERED
    _WS_EX_NOACTIVATE = WS_EX_NOACTIVATE
    _LWA_ALPHA = 0x2
    _GW_HWNDPREV = 3
    _GW_OWNER = 4
    _MONITOR_DEFAULTTOPRIMARY = 1
    _MONITOR_DEFAULTTONEAREST = 2
    _SM_CXPADDEDBORDER = 92
    _DWMWA_EXTENDED_FRAME_BOUNDS = 9

    _FEEDBACK_TOUCH_RIGHTTAP = 2
    _FEEDBACK_TOUCH_PRESSANDHOLD = 9
    _SM_CXDOUBLECLK = 36
    _SM_CYDOUBLECLK = 37
    _SM_CXCURSOR = 13
    _SM_CYCURSOR = 14
    _SM_CONVERTIBLESLATEMODE = 0x2003
    _DWMWA_CLOAKED = 14
    _PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
    _CLSCTX_LOCAL_SERVER = 4
    _COINIT_APARTMENTTHREADED = 0x2
    _STARTF_FORCEONFEEDBACK = 0x00000040
    _CREATE_UNICODE_ENVIRONMENT = 0x00000400
    _CURSOR_FB_RENEW_MS = 6000

    class _POINTER_INFO(ctypes.Structure):
        _fields_ = [
            ("pointerType", wintypes.DWORD),
            ("pointerId", wintypes.UINT),
            ("frameId", wintypes.UINT),
            ("pointerFlags", wintypes.UINT),
            ("sourceDevice", wintypes.HANDLE),
            ("hwndTarget", wintypes.HWND),
            ("ptPixelLocation", wintypes.POINT),
            ("ptHimetricLocation", wintypes.POINT),
            ("ptPixelLocationRaw", wintypes.POINT),
            ("ptHimetricLocationRaw", wintypes.POINT),
            ("dwTime", wintypes.DWORD),
            ("historyCount", wintypes.UINT),
            ("InputData", ctypes.c_int32),
            ("dwKeyStates", wintypes.DWORD),
            ("PerformanceCount", ctypes.c_uint64),
            ("ButtonChangeType", ctypes.c_int),
        ]

    class _WINDOWPOS(ctypes.Structure):
        _fields_ = [
            ("hwnd", ctypes.c_ssize_t),
            ("hwndInsertAfter", ctypes.c_ssize_t),
            ("x", ctypes.c_int),
            ("y", ctypes.c_int),
            ("cx", ctypes.c_int),
            ("cy", ctypes.c_int),
            ("flags", wintypes.UINT),
        ]

    class _MONITORINFO(ctypes.Structure):
        _fields_ = [
            ("cbSize", wintypes.DWORD),
            ("rcMonitor", wintypes.RECT),
            ("rcWork", wintypes.RECT),
            ("dwFlags", wintypes.DWORD),
        ]

    class _GUID(ctypes.Structure):
        _fields_ = [
            ("Data1", wintypes.DWORD),
            ("Data2", wintypes.WORD),
            ("Data3", wintypes.WORD),
            ("Data4", ctypes.c_ubyte * 8),
        ]

    class _STARTUPINFOW(ctypes.Structure):
        _fields_ = [
            ("cb", wintypes.DWORD),
            ("lpReserved", wintypes.LPWSTR),
            ("lpDesktop", wintypes.LPWSTR),
            ("lpTitle", wintypes.LPWSTR),
            ("dwX", wintypes.DWORD),
            ("dwY", wintypes.DWORD),
            ("dwXSize", wintypes.DWORD),
            ("dwYSize", wintypes.DWORD),
            ("dwXCountChars", wintypes.DWORD),
            ("dwYCountChars", wintypes.DWORD),
            ("dwFillAttribute", wintypes.DWORD),
            ("dwFlags", wintypes.DWORD),
            ("wShowWindow", wintypes.WORD),
            ("cbReserved2", wintypes.WORD),
            ("lpReserved2", ctypes.c_void_p),
            ("hStdInput", wintypes.HANDLE),
            ("hStdOutput", wintypes.HANDLE),
            ("hStdError", wintypes.HANDLE),
        ]

    class _PROCESS_INFORMATION(ctypes.Structure):
        _fields_ = [
            ("hProcess", wintypes.HANDLE),
            ("hThread", wintypes.HANDLE),
            ("dwProcessId", wintypes.DWORD),
            ("dwThreadId", wintypes.DWORD),
        ]

    def _guid(d1, d2, d3, b):
        return _GUID(d1, d2, d3, (ctypes.c_ubyte * 8)(*b))

    _CLSID_UIHOST_NO_LAUNCH = _guid(0x4CE576FA, 0x83DC, 0x4F88, (0x95, 0x1C, 0x9D, 0x07, 0x82, 0xB4, 0xE3, 0x76))
    _IID_ITIP_INVOCATION = _guid(0x37C994E7, 0x432B, 0x4834, (0xA2, 0xF7, 0xDC, 0xE1, 0xF1, 0x3B, 0x83, 0x4B))

    _user32 = ctypes.WinDLL("user32")
    _user32.GetPointerInfo.argtypes = [wintypes.UINT, ctypes.POINTER(_POINTER_INFO)]
    _user32.GetPointerInfo.restype = wintypes.BOOL
    _user32.ScreenToClient.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.POINT)]
    _user32.ScreenToClient.restype = wintypes.BOOL
    _user32.GetDoubleClickTime.argtypes = []
    _user32.GetDoubleClickTime.restype = wintypes.UINT
    _user32.GetSystemMetrics.argtypes = [ctypes.c_int]
    _user32.GetSystemMetrics.restype = ctypes.c_int
    _user32.GetForegroundWindow.argtypes = []
    _user32.GetForegroundWindow.restype = wintypes.HWND
    _user32.SetForegroundWindow.argtypes = [wintypes.HWND]
    _user32.SetForegroundWindow.restype = wintypes.BOOL
    _user32.SetFocus.argtypes = [wintypes.HWND]
    _user32.SetFocus.restype = wintypes.HWND
    _user32.GetDesktopWindow.argtypes = []
    _user32.GetDesktopWindow.restype = wintypes.HWND
    _user32.FindWindowW.argtypes = [wintypes.LPCWSTR, wintypes.LPCWSTR]
    _user32.FindWindowW.restype = wintypes.HWND
    _user32.IsWindowVisible.argtypes = [wintypes.HWND]
    _user32.IsWindowVisible.restype = wintypes.BOOL
    _user32.IsWindow.argtypes = [wintypes.HWND]
    _user32.IsWindow.restype = wintypes.BOOL
    _user32.GetWindow.argtypes = [wintypes.HWND, wintypes.UINT]
    _user32.GetWindow.restype = wintypes.HWND
    _user32.SetWindowPos.argtypes = [
        wintypes.HWND,
        ctypes.c_ssize_t,
        ctypes.c_int,
        ctypes.c_int,
        ctypes.c_int,
        ctypes.c_int,
        wintypes.UINT,
    ]
    _user32.SetWindowPos.restype = wintypes.BOOL
    _user32.GetWindowRect.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.RECT)]
    _user32.GetWindowRect.restype = wintypes.BOOL
    _user32.GetClientRect.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.RECT)]
    _user32.GetClientRect.restype = wintypes.BOOL
    _user32.ClientToScreen.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.POINT)]
    _user32.ClientToScreen.restype = wintypes.BOOL
    _user32.MonitorFromWindow.argtypes = [wintypes.HWND, wintypes.DWORD]
    _user32.MonitorFromWindow.restype = wintypes.HANDLE
    _user32.MonitorFromPoint.argtypes = [wintypes.POINT, wintypes.DWORD]
    _user32.MonitorFromPoint.restype = wintypes.HANDLE
    _user32.GetMonitorInfoW.argtypes = [wintypes.HANDLE, ctypes.POINTER(_MONITORINFO)]
    _user32.GetMonitorInfoW.restype = wintypes.BOOL
    _user32.AdjustWindowRectEx.argtypes = [ctypes.POINTER(wintypes.RECT), wintypes.DWORD, wintypes.BOOL, wintypes.DWORD]
    _user32.AdjustWindowRectEx.restype = wintypes.BOOL
    if hasattr(_user32, "AdjustWindowRectExForDpi"):
        _user32.AdjustWindowRectExForDpi.argtypes = [
            ctypes.POINTER(wintypes.RECT),
            wintypes.DWORD,
            wintypes.BOOL,
            wintypes.DWORD,
            wintypes.UINT,
        ]
        _user32.AdjustWindowRectExForDpi.restype = wintypes.BOOL
    if hasattr(_user32, "GetSystemMetricsForDpi"):
        _user32.GetSystemMetricsForDpi.argtypes = [ctypes.c_int, wintypes.UINT]
        _user32.GetSystemMetricsForDpi.restype = ctypes.c_int
    _user32.GetClassNameW.argtypes = [wintypes.HWND, wintypes.LPWSTR, ctypes.c_int]
    _user32.GetClassNameW.restype = ctypes.c_int
    _user32.GetWindowThreadProcessId.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.DWORD)]
    _user32.GetWindowThreadProcessId.restype = wintypes.DWORD
    _WNDENUMPROC = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.HWND, wintypes.LPARAM)
    _user32.EnumWindows.argtypes = [_WNDENUMPROC, wintypes.LPARAM]
    _user32.EnumWindows.restype = wintypes.BOOL
    _user32.GetMessageExtraInfo.argtypes = []
    _user32.GetMessageExtraInfo.restype = ctypes.c_size_t
    _user32.LoadCursorW.argtypes = [wintypes.HINSTANCE, ctypes.c_void_p]
    _user32.LoadCursorW.restype = wintypes.HANDLE
    _user32.GetCursor.argtypes = []
    _user32.GetCursor.restype = wintypes.HANDLE
    _user32.SetCursor.argtypes = [wintypes.HANDLE]
    _user32.SetCursor.restype = wintypes.HANDLE
    _user32.DestroyCursor.argtypes = [wintypes.HANDLE]
    _user32.DestroyCursor.restype = wintypes.BOOL
    _user32.CreateIconFromResourceEx.argtypes = [
        ctypes.c_char_p,
        wintypes.DWORD,
        wintypes.BOOL,
        wintypes.DWORD,
        ctypes.c_int,
        ctypes.c_int,
        wintypes.UINT,
    ]
    _user32.CreateIconFromResourceEx.restype = wintypes.HANDLE
    _user32.GetCursorPos.argtypes = [ctypes.POINTER(wintypes.POINT)]
    _user32.GetCursorPos.restype = wintypes.BOOL
    _user32.WindowFromPoint.argtypes = [wintypes.POINT]
    _user32.WindowFromPoint.restype = wintypes.HWND
    _user32.IsChild.argtypes = [wintypes.HWND, wintypes.HWND]
    _user32.IsChild.restype = wintypes.BOOL
    _user32.SendMessageW.argtypes = [wintypes.HWND, wintypes.UINT, wintypes.WPARAM, wintypes.LPARAM]
    _user32.SendMessageW.restype = ctypes.c_ssize_t
    _user32.CallWindowProcW.argtypes = [
        ctypes.c_void_p,
        wintypes.HWND,
        wintypes.UINT,
        wintypes.WPARAM,
        wintypes.LPARAM,
    ]
    _user32.CallWindowProcW.restype = ctypes.c_ssize_t
    if hasattr(_user32, "GetWindowLongPtrW"):
        _get_window_long_ptr = _user32.GetWindowLongPtrW
        _set_window_long_ptr = _user32.SetWindowLongPtrW
    else:
        _get_window_long_ptr = _user32.GetWindowLongW
        _set_window_long_ptr = _user32.SetWindowLongW
    _get_window_long_ptr.argtypes = [wintypes.HWND, ctypes.c_int]
    _get_window_long_ptr.restype = ctypes.c_ssize_t
    _set_window_long_ptr.argtypes = [wintypes.HWND, ctypes.c_int, ctypes.c_ssize_t]
    _set_window_long_ptr.restype = ctypes.c_ssize_t
    _user32.SetLayeredWindowAttributes.argtypes = [wintypes.HWND, wintypes.COLORREF, ctypes.c_ubyte, wintypes.DWORD]
    _user32.SetLayeredWindowAttributes.restype = wintypes.BOOL
    if hasattr(_user32, "GetDpiForWindow"):
        _user32.GetDpiForWindow.argtypes = [wintypes.HWND]
        _user32.GetDpiForWindow.restype = wintypes.UINT
    if hasattr(_user32, "SetWindowFeedbackSetting"):
        _user32.SetWindowFeedbackSetting.argtypes = [
            wintypes.HWND,
            ctypes.c_int,
            wintypes.DWORD,
            wintypes.UINT,
            ctypes.c_void_p,
        ]
        _user32.SetWindowFeedbackSetting.restype = wintypes.BOOL

    _kernel32 = ctypes.WinDLL("kernel32")
    _kernel32.OpenProcess.argtypes = [wintypes.DWORD, wintypes.BOOL, wintypes.DWORD]
    _kernel32.OpenProcess.restype = wintypes.HANDLE
    _kernel32.CloseHandle.argtypes = [wintypes.HANDLE]
    _kernel32.CloseHandle.restype = wintypes.BOOL
    _kernel32.QueryFullProcessImageNameW.argtypes = [
        wintypes.HANDLE,
        wintypes.DWORD,
        wintypes.LPWSTR,
        ctypes.POINTER(wintypes.DWORD),
    ]
    _kernel32.QueryFullProcessImageNameW.restype = wintypes.BOOL
    _kernel32.CreateEventW.argtypes = [ctypes.c_void_p, wintypes.BOOL, wintypes.BOOL, wintypes.LPCWSTR]
    _kernel32.CreateEventW.restype = wintypes.HANDLE
    _kernel32.SetEvent.argtypes = [wintypes.HANDLE]
    _kernel32.SetEvent.restype = wintypes.BOOL
    _kernel32.CreateProcessW.argtypes = [
        wintypes.LPCWSTR,
        wintypes.LPWSTR,
        ctypes.c_void_p,
        ctypes.c_void_p,
        wintypes.BOOL,
        wintypes.DWORD,
        ctypes.c_void_p,
        wintypes.LPCWSTR,
        ctypes.POINTER(_STARTUPINFOW),
        ctypes.POINTER(_PROCESS_INFORMATION),
    ]
    _kernel32.CreateProcessW.restype = wintypes.BOOL

    _dwmapi = ctypes.WinDLL("dwmapi")
    _dwmapi.DwmGetWindowAttribute.argtypes = [
        wintypes.HWND,
        wintypes.DWORD,
        ctypes.c_void_p,
        wintypes.DWORD,
    ]
    _dwmapi.DwmGetWindowAttribute.restype = ctypes.c_long

    _ole32 = ctypes.WinDLL("ole32")
    _ole32.CoInitializeEx.argtypes = [ctypes.c_void_p, wintypes.DWORD]
    _ole32.CoInitializeEx.restype = ctypes.c_long
    _ole32.CoCreateInstance.argtypes = [
        ctypes.POINTER(_GUID),
        ctypes.c_void_p,
        wintypes.DWORD,
        ctypes.POINTER(_GUID),
        ctypes.POINTER(ctypes.c_void_p),
    ]
    _ole32.CoCreateInstance.restype = ctypes.c_long

    _shell32 = ctypes.WinDLL("shell32")
    _shell32.ShellExecuteW.argtypes = [
        wintypes.HWND,
        wintypes.LPCWSTR,
        wintypes.LPCWSTR,
        wintypes.LPCWSTR,
        wintypes.LPCWSTR,
        ctypes.c_int,
    ]
    _shell32.ShellExecuteW.restype = ctypes.c_void_p

    def _window_dpi_scale(hwnd):
        if hwnd and hasattr(_user32, "GetDpiForWindow"):
            dpi = _user32.GetDpiForWindow(hwnd)
            if dpi:
                return max(0.5, dpi / 96.0)
        return 1.0

    _slate_mode_cache = SlateModeCache(
        lambda: _user32.GetSystemMetrics(_SM_CONVERTIBLESLATEMODE),
        ttl_s=1.0,
        clock=monotonic,
    )

    def _should_auto_invoke_touch_keyboard():
        if _slate_mode_cache.is_slate_mode():
            return True
        try:
            with winreg.OpenKey(winreg.HKEY_CURRENT_USER, r"SOFTWARE\Microsoft\TabletTip\1.7") as k:
                val, _ = winreg.QueryValueEx(k, "EnableDesktopModeAutoInvoke")
                return int(val) == 1
        except OSError:
            return False

    def _is_window_uncloaked_large(hwnd):
        if not hwnd or not _user32.IsWindowVisible(hwnd):
            return False
        cloaked = ctypes.c_int(0)
        if _dwmapi.DwmGetWindowAttribute(hwnd, _DWMWA_CLOAKED, ctypes.byref(cloaked), ctypes.sizeof(cloaked)) == 0:
            if cloaked.value != 0:
                return False
        rc = wintypes.RECT()
        if not _user32.GetWindowRect(hwnd, ctypes.byref(rc)):
            return False
        return (rc.right - rc.left) > 200 and (rc.bottom - rc.top) > 120

    def _is_touch_keyboard_visible():
        iptip = _user32.FindWindowW("IPTip_Main_Window", None)
        if _is_window_uncloaked_large(iptip):
            return True
        found = [False]
        cbuf = ctypes.create_unicode_buffer(256)
        pbuf = ctypes.create_unicode_buffer(512)

        def _enum_cb(hwnd, _lp):
            if not _is_window_uncloaked_large(hwnd):
                return True
            if _user32.GetClassNameW(hwnd, cbuf, 256) and cbuf.value == "Windows.UI.Core.CoreWindow":
                pid = wintypes.DWORD(0)
                _user32.GetWindowThreadProcessId(hwnd, ctypes.byref(pid))
                if pid.value:
                    hp = _kernel32.OpenProcess(_PROCESS_QUERY_LIMITED_INFORMATION, False, pid.value)
                    if hp:
                        try:
                            sz = wintypes.DWORD(512)
                            if _kernel32.QueryFullProcessImageNameW(hp, 0, pbuf, ctypes.byref(sz)):
                                exe = pbuf.value.rsplit("\\", 1)[-1].lower()
                                if exe in ("textinputhost.exe", "tabtip.exe"):
                                    found[0] = True
                                    return False
                        finally:
                            _kernel32.CloseHandle(hp)
            return True

        _user32.EnumWindows(_WNDENUMPROC(_enum_cb), 0)
        return found[0]

    def _show_touch_keyboard():
        try:
            _ole32.CoInitializeEx(None, _COINIT_APARTMENTTHREADED)
            tip = ctypes.c_void_p()
            hr = _ole32.CoCreateInstance(
                ctypes.byref(_CLSID_UIHOST_NO_LAUNCH),
                None,
                _CLSCTX_LOCAL_SERVER,
                ctypes.byref(_IID_ITIP_INVOCATION),
                ctypes.byref(tip),
            )
            if hr == 0 and tip.value:
                vtable = ctypes.cast(tip, ctypes.POINTER(ctypes.POINTER(ctypes.c_void_p))).contents
                toggle_fn = ctypes.WINFUNCTYPE(ctypes.c_long, ctypes.c_void_p, wintypes.HWND)(vtable[3])
                release_fn = ctypes.WINFUNCTYPE(ctypes.c_ulong, ctypes.c_void_p)(vtable[2])
                try:
                    if toggle_fn(tip, _user32.GetDesktopWindow()) == 0:
                        return
                finally:
                    release_fn(tip)
        except Exception:
            pass
        tabtip = r"C:\Program Files\Common Files\microsoft shared\ink\TabTip.exe"
        if os.path.exists(tabtip):
            _shell32.ShellExecuteW(None, "open", tabtip, None, None, 1)

    _active_native_touches = set()  # (hwnd, pid)
    _last_native_touch_time = 0.0
    _live_windows = set()
    _reclamp_timer_id = 0
    _appstarting_cursor = None
    _xfce_progress_cursor = 0
    _xfce_progress_cursor_key = None
    _xfce_progress_cursor_gen = 0
    _fb_event = None
    _fb_timer = 0
    _fb_seq = 0
    _fb_active = False

    def _get_appstarting_cursor():
        global _appstarting_cursor
        if _appstarting_cursor is None:
            _appstarting_cursor = _user32.LoadCursorW(None, _IDC_APPSTARTING) or 0
        return _appstarting_cursor

    def _get_in_app_progress_cursor():
        return _xfce_progress_cursor or _get_appstarting_cursor()

    def _destroy_xfce_progress_cursor():
        global _xfce_progress_cursor, _xfce_progress_cursor_key
        old = _xfce_progress_cursor
        _xfce_progress_cursor = 0
        _xfce_progress_cursor_key = None
        if old:
            try:
                _user32.DestroyCursor(old)
            except Exception:
                pass

    def _set_xfce_progress_cursor(hcur, key):
        global _xfce_progress_cursor, _xfce_progress_cursor_key
        old = _xfce_progress_cursor
        _xfce_progress_cursor = int(hcur or 0)
        _xfce_progress_cursor_key = key
        if old and old != _xfce_progress_cursor:
            try:
                _user32.DestroyCursor(old)
            except Exception:
                pass

    def _signal_close_fb_event(ev):
        if not ev:
            return
        try:
            _kernel32.SetEvent(ev)
        except Exception:
            pass
        try:
            _kernel32.CloseHandle(ev)
        except Exception:
            pass

    def _spawn_feedback_helper():
        global _fb_seq
        _fb_seq += 1
        pid = os.getpid()
        ev_name = f"Local\\pvm-cursor-fb-{pid}-{_fb_seq}"
        ev = _kernel32.CreateEventW(None, True, False, ev_name)
        if not ev:
            return None
        exe = sys.executable
        if not exe or not os.path.exists(exe):
            _signal_close_fb_event(ev)
            return None
        env_block = build_env_block(os.environ, {"PVM_CURSOR_FEEDBACK": f"{pid},{ev_name}"})
        env_buf = ctypes.create_unicode_buffer(env_block)
        si = _STARTUPINFOW()
        si.cb = ctypes.sizeof(_STARTUPINFOW)
        si.dwFlags = _STARTF_FORCEONFEEDBACK
        pi = _PROCESS_INFORMATION()
        cmd = ctypes.create_unicode_buffer(f'"{exe}"')
        ok = _kernel32.CreateProcessW(
            exe,
            cmd,
            None,
            None,
            False,
            _CREATE_UNICODE_ENVIRONMENT,
            ctypes.byref(env_buf),
            None,
            ctypes.byref(si),
            ctypes.byref(pi),
        )
        if not ok:
            _signal_close_fb_event(ev)
            return None
        if pi.hProcess:
            _kernel32.CloseHandle(pi.hProcess)
        if pi.hThread:
            _kernel32.CloseHandle(pi.hThread)
        return ev

    def _renew_cursor_feedback():
        global _fb_event, _fb_timer
        if not _fb_active:
            _fb_timer = 0
            return False
        new_ev = _spawn_feedback_helper()
        old_ev = _fb_event
        _fb_event = new_ev
        _signal_close_fb_event(old_ev)
        return bool(new_ev)

    def _start_cursor_feedback():
        global _fb_active, _fb_event, _fb_timer
        if _fb_active:
            return
        _fb_active = True
        _fb_event = _spawn_feedback_helper()
        try:
            from xpra.os_util import gi_import
            GLib = gi_import("GLib")
            _fb_timer = GLib.timeout_add(_CURSOR_FB_RENEW_MS, _renew_cursor_feedback)
        except Exception:
            _fb_timer = 0

    def _stop_cursor_feedback():
        global _fb_active, _fb_event, _fb_timer
        _fb_active = False
        tid, _fb_timer = _fb_timer, 0
        if tid:
            try:
                from xpra.os_util import gi_import
                gi_import("GLib").source_remove(tid)
            except Exception:
                pass
        old_ev, _fb_event = _fb_event, None
        _signal_close_fb_event(old_ev)

    def _client_cursor_target_size(client):
        fw = int(_user32.GetSystemMetrics(_SM_CXCURSOR) or 32)
        fh = int(_user32.GetSystemMetrics(_SM_CYCURSOR) or 32)
        try:
            from xpra.os_util import gi_import
            Gdk = gi_import("Gdk")
            disp = Gdk.Display.get_default()
            if disp is not None:
                mw, mh = disp.get_maximal_cursor_size()
                if mw > 0 and mh > 0:
                    fw = min(fw, int(mw))
                    fh = min(fh, int(mh))
        except Exception:
            pass
        xs = float(getattr(client, "xscale", 1.0) or 1.0) if client is not None else 1.0
        ys = float(getattr(client, "yscale", 1.0) or 1.0) if client is not None else 1.0
        return (max(16, fw), max(16, fh), xs, ys)

    def _on_progress_cursor_packet(client, packet):
        global _xfce_progress_cursor_gen
        try:
            w = int(packet[1])
            h = int(packet[2])
            xhot = int(packet[3])
            yhot = int(packet[4])
            delays = list(packet[5] or ())
            payload = packet[6]
        except (IndexError, TypeError, ValueError):
            return
        if w <= 0 or h <= 0 or payload is None:
            return
        try:
            raw_comp = payload.data if hasattr(payload, "data") else payload
            raw = zlib.decompress(bytes(raw_comp))
        except Exception as e:
            print("pvm: decompress progress cursor: %s" % e, file=sys.stderr)
            return
        frame_len = w * h * 4
        nframes = len(raw) // frame_len
        if nframes <= 0:
            return
        tw, th, xs, ys = _client_cursor_target_size(client)
        crc = zlib.crc32(raw) & 0xFFFFFFFF
        key = (w, h, xhot, yhot, tw, th, round(xs, 3), round(ys, 3), nframes, len(raw), crc)
        if _xfce_progress_cursor and _xfce_progress_cursor_key == key:
            return
        _xfce_progress_cursor_gen += 1
        gen = _xfce_progress_cursor_gen

        def _install(ani_bytes):
            if gen != _xfce_progress_cursor_gen or not ani_bytes:
                return False
            hcur = _user32.CreateIconFromResourceEx(ani_bytes, len(ani_bytes), False, 0x00030000, 0, 0, 0)
            if not hcur:
                print("pvm: CreateIconFromResourceEx failed for progress .ani", file=sys.stderr)
                return False
            _set_xfce_progress_cursor(hcur, key)
            if getattr(client, "_pvm_busy", False):
                for win in list(_live_windows):
                    try:
                        _refresh_window_cursor_if_hovered(win, only_when_appstarting=True)
                    except Exception:
                        pass
            return False

        def _build():
            frames = []
            nxhot = xhot
            nyhot = yhot
            for i in range(nframes):
                if gen != _xfce_progress_cursor_gen:
                    return None
                chunk = raw[i * frame_len : (i + 1) * frame_len]
                nrgba, _nw, _nh, fxhot, fyhot = normalize_cursor_frame(chunk, w, h, xhot, yhot, tw, th, xs, ys)
                frames.append(nrgba)
                if i == 0:
                    nxhot, nyhot = fxhot, fyhot
            return build_ani_bytes(frames, tw, th, nxhot, nyhot, delays)

        try:
            import threading
            from xpra.os_util import gi_import
            GLib = gi_import("GLib")

            def _worker():
                ani_bytes = _build()
                if ani_bytes and gen == _xfce_progress_cursor_gen:
                    GLib.idle_add(_install, ani_bytes)

            threading.Thread(target=_worker, name="pvm-cursor-ani", daemon=True).start()
        except Exception:
            ani_bytes = _build()
            if ani_bytes:
                _install(ani_bytes)

    def _set_client_busy(client, busy):
        flag = bool(busy)
        if client is not None:
            client._pvm_busy = flag
        if flag:
            _start_cursor_feedback()
        else:
            _stop_cursor_feedback()
        if client is not None:
            id_map = getattr(client, "_id_to_window", None)
            targets = tuple(id_map.values()) if isinstance(id_map, dict) else tuple(_live_windows)
        else:
            targets = tuple(_live_windows)
        for w in targets:
            if w is None or getattr(w, "_is_tray", False):
                continue
            try:
                _refresh_window_cursor_if_hovered(w, only_when_appstarting=False)
            except Exception:
                pass

    def _window_should_show_appstarting(window):
        client = getattr(window, "_client", None)
        busy = bool(getattr(client, "_pvm_busy", False) if client is not None else getattr(window, "_pvm_busy", False))
        cursor_data = getattr(window, "_pvm_cursor_data", None)
        if cursor_data is None and client is not None:
            cursors = getattr(client, "_cursors", None)
            if isinstance(cursors, dict):
                cursor_data = cursors.get(window)
            if cursor_data is None:
                cursor_data = getattr(client, "_last_cursor_data", None)
        default_cd = getattr(client, "default_cursor_data", None) if client is not None else None
        if is_explicit_progress_cursor(cursor_data):
            return True
        if not busy:
            return False
        return is_busy_replaceable_cursor(cursor_data, default_cd)

    def _refresh_window_cursor_if_hovered(window, only_when_appstarting=False):
        hwnd = _window_hwnd(window)
        if not hwnd or not _user32.IsWindow(hwnd):
            return
        pt = wintypes.POINT()
        if not _user32.GetCursorPos(ctypes.byref(pt)):
            return
        hit_hwnd = _user32.WindowFromPoint(pt)
        if not hit_hwnd:
            return
        if int(hit_hwnd) != hwnd and not _user32.IsChild(hwnd, hit_hwnd):
            return
        ht = int(_user32.SendMessageW(hwnd, _WM_NCHITTEST, 0, ((pt.y & 0xFFFF) << 16) | (pt.x & 0xFFFF)))
        if ht == HTCLIENT:
            if _window_should_show_appstarting(window):
                hcur = _get_in_app_progress_cursor()
                if hcur and _user32.GetCursor() != hcur:
                    _user32.SetCursor(hcur)
            elif not only_when_appstarting:
                _user32.SendMessageW(hwnd, _WM_SETCURSOR, hwnd, (WM_MOUSEMOVE << 16) | HTCLIENT)
        elif ht in _TITLEBAR_HT:
            client = getattr(window, "_client", None)
            busy = bool(getattr(client, "_pvm_busy", False) if client is not None else getattr(window, "_pvm_busy", False))
            if busy:
                hcur = _get_appstarting_cursor()
                if hcur and _user32.GetCursor() != hcur:
                    _user32.SetCursor(hcur)
            elif not only_when_appstarting:
                _user32.SendMessageW(hwnd, _WM_SETCURSOR, hwnd, (WM_MOUSEMOVE << 16) | ht)

    def _chain_window_hook(hooks, msg, handler):
        mmap = getattr(hooks, "_message_map", None)
        prev = mmap.get(msg) if isinstance(mmap, dict) else None
        if prev is None or prev is handler:
            hooks.add_window_event_handler(msg, handler)
            return

        def _chained(h, m, wp, lp):
            res = handler(h, m, wp, lp)
            if res is not None:
                return res
            return prev(h, m, wp, lp)

        hooks.add_window_event_handler(msg, _chained)

    def _is_hwnd_uncloaked_visible(hwnd):
        if not hwnd or not _user32.IsWindowVisible(hwnd):
            return False
        cloaked = ctypes.c_int(0)
        if _dwmapi.DwmGetWindowAttribute(hwnd, _DWMWA_CLOAKED, ctypes.byref(cloaked), ctypes.sizeof(cloaked)) == 0:
            if cloaked.value != 0:
                return False
        return True

    def _window_hwnd(window):
        if window is None:
            return 0
        h = getattr(window, "_pvm_touch_hwnd", None)
        if h:
            return int(h)
        try:
            from xpra.platform.win32.gui import get_window_handle
            return int(get_window_handle(window) or 0)
        except Exception:
            return 0

    def _is_or_window(window):
        if window is None:
            return False
        if hasattr(window, "is_OR"):
            try:
                return bool(window.is_OR())
            except Exception:
                pass
        return bool(getattr(window, "_override_redirect", False))

    def _resolve_popup_owner(popup_win):
        """Return (anchor_win, root_owner_win) for an override-redirect popup."""
        client = getattr(popup_win, "_client", None)
        if client is None:
            return (None, None)
        meta = getattr(popup_win, "_metadata", None)
        anchor = None
        if meta is not None and hasattr(client, "find_window"):
            for key in ("transient-for", "parent"):
                try:
                    cand = client.find_window(meta, key)
                except Exception:
                    cand = None
                if cand is not None and cand is not popup_win:
                    anchor = cand
                    break

        if anchor is not None:
            root = anchor
            seen = {id(popup_win), id(anchor)}
            for _ in range(8):
                if not _is_or_window(root):
                    return (anchor, root)
                nxt = getattr(root, "_pvm_root_owner_win", None)
                if nxt is None and hasattr(client, "find_window"):
                    rmeta = getattr(root, "_metadata", None)
                    if rmeta is not None:
                        for key in ("transient-for", "parent"):
                            try:
                                nxt = client.find_window(rmeta, key)
                            except Exception:
                                nxt = None
                            if nxt is not None:
                                break
                if nxt is None or id(nxt) in seen:
                    break
                seen.add(id(nxt))
                root = nxt
            if not _is_or_window(root):
                return (anchor, root)

        id_map = getattr(client, "_id_to_window", None) or {}
        normals = [
            w for w in id_map.values()
            if w is not None and w is not popup_win and not _is_or_window(w) and not getattr(w, "_is_tray", False)
            and _window_hwnd(w)
        ]
        if not normals:
            return (anchor, None)

        focused_wid = getattr(client, "_focused", 0)
        focused_win = id_map.get(focused_wid) if focused_wid else None
        if focused_win is not None and _is_or_window(focused_win):
            focused_win = getattr(focused_win, "_pvm_root_owner_win", None)
        last_normal = getattr(client, "_pvm_last_normal_win", None)
        preferred = focused_win if (focused_win in normals) else (last_normal if (last_normal in normals) else None)

        pid = 0
        cinst = None
        if meta is not None:
            try:
                pid = int(meta.intget("pid", 0)) if hasattr(meta, "intget") else int(meta.get("pid", 0) or 0)
            except Exception:
                pid = 0
            try:
                cinst = tuple(meta.get("class-instance") or ()) or None
            except Exception:
                cinst = None

        if pid > 0:
            pid_matches = []
            for w in normals:
                wm = getattr(w, "_metadata", None)
                wpid = 0
                if wm is not None:
                    try:
                        wpid = int(wm.intget("pid", 0)) if hasattr(wm, "intget") else int(wm.get("pid", 0) or 0)
                    except Exception:
                        wpid = 0
                if wpid == pid:
                    pid_matches.append(w)
            if pid_matches:
                chosen = preferred if (preferred in pid_matches) else pid_matches[0]
                return (anchor or chosen, chosen)

        if cinst:
            cls_matches = []
            for w in normals:
                wm = getattr(w, "_metadata", None)
                wc = None
                if wm is not None:
                    try:
                        wc = tuple(wm.get("class-instance") or ()) or None
                    except Exception:
                        wc = None
                if wc and wc == cinst:
                    cls_matches.append(w)
            if cls_matches:
                chosen = preferred if (preferred in cls_matches) else cls_matches[0]
                return (anchor or chosen, chosen)

        if preferred is not None:
            return (anchor or preferred, preferred)

        fg = int(_user32.GetForegroundWindow() or 0)
        for w in normals:
            if _window_hwnd(w) == fg:
                return (anchor or w, w)
        return (anchor or normals[-1], normals[-1])

    def _belongs_to_root_owner(cur_hwnd, root_owner_hwnd, owner_popup_hwnds):
        if not cur_hwnd or not root_owner_hwnd:
            return False
        if cur_hwnd == root_owner_hwnd or cur_hwnd in owner_popup_hwnds:
            return True
        ow = cur_hwnd
        for _ in range(8):
            ow = int(_user32.GetWindow(ow, _GW_OWNER) or 0)
            if not ow:
                return False
            if ow == root_owner_hwnd or ow in owner_popup_hwnds:
                return True
        return False

    def _collect_z_above_chain(anchor_hwnd, root_owner_hwnd, owner_popup_hwnds):
        chain = []
        cur = int(_user32.GetWindow(anchor_hwnd, _GW_HWNDPREV) or 0)
        steps = 0
        while cur and steps < 256:
            steps += 1
            ex = int(_get_window_long_ptr(cur, _GWL_EXSTYLE))
            is_topmost = bool(ex & _WS_EX_TOPMOST)
            belongs = _belongs_to_root_owner(cur, root_owner_hwnd, owner_popup_hwnds)
            is_vis = False if (belongs or is_topmost) else _is_hwnd_uncloaked_visible(cur)
            chain.append((cur, is_vis, is_topmost, belongs))
            if is_vis or is_topmost:
                break
            cur = int(_user32.GetWindow(cur, _GW_HWNDPREV) or 0)
        return chain

    def _owner_popup_hwnds(root_owner_win, root_owner_hwnd):
        res = {root_owner_hwnd} if root_owner_hwnd else set()
        for w in list(_live_windows):
            if _is_or_window(w) and getattr(w, "_pvm_root_owner_win", None) is root_owner_win:
                h = _window_hwnd(w)
                if h:
                    res.add(h)
        return res

    def sync_popup_zorder(window):
        if not _is_or_window(window) or getattr(window, "_pvm_in_zorder_sync", False):
            return
        hwnd = _window_hwnd(window)
        if not hwnd or not _user32.IsWindow(hwnd):
            return
        anchor_win, root_owner_win = _resolve_popup_owner(window)
        window._pvm_anchor_win = anchor_win
        window._pvm_root_owner_win = root_owner_win
        anchor_hwnd = _window_hwnd(anchor_win)
        root_owner_hwnd = _window_hwnd(root_owner_win) or anchor_hwnd
        keep_above = bool(getattr(root_owner_win, "_above", False)) if root_owner_win is not None else False

        if anchor_hwnd and _user32.IsWindow(anchor_hwnd):
            cur_parent = int(_get_window_long_ptr(hwnd, _GWLP_HWNDPARENT) or 0)
            if cur_parent != anchor_hwnd:
                _set_window_long_ptr(hwnd, _GWLP_HWNDPARENT, anchor_hwnd)

        ex = int(_get_window_long_ptr(hwnd, _GWL_EXSTYLE))
        popup_is_topmost = bool(ex & _WS_EX_TOPMOST)
        pop_set = _owner_popup_hwnds(root_owner_win, root_owner_hwnd)
        chain = _collect_z_above_chain(anchor_hwnd, root_owner_hwnd, pop_set) if anchor_hwnd else ()
        target_after, need_demote = compute_popup_insert_after(
            hwnd, anchor_hwnd, chain, popup_is_topmost, keep_above
        )
        swp_flags = SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE | SWP_NOOWNERZORDER
        window._pvm_in_zorder_sync = True
        try:
            if need_demote:
                _user32.SetWindowPos(hwnd, HWND_NOTOPMOST, 0, 0, 0, 0, swp_flags)
            if target_after is not None:
                _user32.SetWindowPos(hwnd, int(target_after), 0, 0, 0, 0, swp_flags)
        finally:
            window._pvm_in_zorder_sync = False

    def on_window_above_changed(owner_win):
        if owner_win is None or _is_or_window(owner_win):
            return
        for w in list(_live_windows):
            if _is_or_window(w) and getattr(w, "_pvm_root_owner_win", None) is owner_win:
                try:
                    sync_popup_zorder(w)
                except Exception:
                    pass

    def _workarea_for_hwnd(hwnd):
        mon = _user32.MonitorFromWindow(hwnd, _MONITOR_DEFAULTTONEAREST) if hwnd else None
        if not mon:
            mon = _user32.MonitorFromPoint(wintypes.POINT(0, 0), _MONITOR_DEFAULTTOPRIMARY)
        if not mon:
            return None
        mi = _MONITORINFO()
        mi.cbSize = ctypes.sizeof(_MONITORINFO)
        if not _user32.GetMonitorInfoW(mon, ctypes.byref(mi)):
            return None
        rw = mi.rcWork
        ww = rw.right - rw.left
        wh = rw.bottom - rw.top
        if ww <= 0 or wh <= 0:
            return None
        return (rw.left, rw.top, ww, wh)

    def _workarea_for_point(x_phys, y_phys):
        mon = _user32.MonitorFromPoint(wintypes.POINT(int(x_phys), int(y_phys)), _MONITOR_DEFAULTTONEAREST)
        if not mon:
            mon = _user32.MonitorFromPoint(wintypes.POINT(0, 0), _MONITOR_DEFAULTTOPRIMARY)
        if not mon:
            return None
        mi = _MONITORINFO()
        mi.cbSize = ctypes.sizeof(_MONITORINFO)
        if not _user32.GetMonitorInfoW(mon, ctypes.byref(mi)):
            return None
        rw = mi.rcWork
        ww = rw.right - rw.left
        wh = rw.bottom - rw.top
        if ww <= 0 or wh <= 0:
            return None
        return (rw.left, rw.top, ww, wh)

    def _estimate_decorated_frame_extents(dpi=96):
        rc = wintypes.RECT(0, 0, 400, 300)
        style = _WS_CAPTION | _WS_THICKFRAME | _WS_SYSMENU
        ok = False
        if hasattr(_user32, "AdjustWindowRectExForDpi") and dpi > 0:
            ok = bool(_user32.AdjustWindowRectExForDpi(ctypes.byref(rc), style, False, 0, int(dpi)))
        if not ok:
            _user32.AdjustWindowRectEx(ctypes.byref(rc), style, False, 0)
        pad = 0
        if hasattr(_user32, "GetSystemMetricsForDpi") and dpi > 0:
            pad = max(0, int(_user32.GetSystemMetricsForDpi(_SM_CXPADDEDBORDER, int(dpi))))
        else:
            pad = max(0, int(_user32.GetSystemMetrics(_SM_CXPADDEDBORDER)))
        # Subtract Windows 10/11 invisible resize border on left/right/bottom so
        # the visible window fills up to the workarea without an unused gap.
        fl = max(1, -rc.left - pad)
        fr = max(1, (rc.right - 400) - pad)
        fb = max(1, (rc.bottom - 300) - pad)
        ft = max(1, -rc.top)
        return (fl, ft, fr, fb)

    def _hwnd_visible_frame_extents(window, hwnd):
        decorated = True
        if hasattr(window, "get_decorated"):
            try:
                decorated = bool(window.get_decorated())
            except Exception:
                decorated = True
        if not decorated:
            return (0, 0, 0, 0)
        if hwnd and _user32.IsWindow(hwnd) and _user32.IsWindowVisible(hwnd):
            ext = wintypes.RECT()
            cli = wintypes.RECT()
            pt = wintypes.POINT(0, 0)
            if (
                _dwmapi.DwmGetWindowAttribute(hwnd, _DWMWA_EXTENDED_FRAME_BOUNDS, ctypes.byref(ext), ctypes.sizeof(ext)) == 0
                and _user32.GetClientRect(hwnd, ctypes.byref(cli))
                and (cli.right - cli.left) > 0
                and (cli.bottom - cli.top) > 0
                and _user32.ClientToScreen(hwnd, ctypes.byref(pt))
            ):
                fl = max(0, pt.x - ext.left)
                ft = max(0, pt.y - ext.top)
                fr = max(0, ext.right - (pt.x + cli.right))
                fb = max(0, ext.bottom - (pt.y + cli.bottom))
                return (fl, ft, fr, fb)
        dpi = int(_user32.GetDpiForWindow(hwnd) or 96) if (hwnd and hasattr(_user32, "GetDpiForWindow")) else 96
        return _estimate_decorated_frame_extents(dpi)

    def _window_min_client_size(window, gscale):
        min_w, min_h = 1, 1
        hooks = getattr(window, "win32hooks", None)
        hmin = getattr(hooks, "min_size", None) if hooks is not None else None
        if hmin and len(hmin) >= 2 and (hmin[0] > 0 or hmin[1] > 0):
            min_w = max(min_w, int(hmin[0]) // gscale)
            min_h = max(min_h, int(hmin[1]) // gscale)
        sc = getattr(window, "size_constraints", None)
        mp = _extract_hint_pair(sc, "minimum-size")
        if mp:
            sx = window.sx(mp[0]) if hasattr(window, "sx") else mp[0]
            sy = window.sy(mp[1]) if hasattr(window, "sy") else mp[1]
            min_w = max(min_w, int(sx))
            min_h = max(min_h, int(sy))
        return (min_w, min_h)

    def _is_client_window_clampable(window):
        if window is None:
            return False
        gtk_res = True
        if hasattr(window, "get_resizable"):
            try:
                gtk_res = bool(window.get_resizable())
            except Exception:
                gtk_res = True
        return is_window_auto_clampable(
            is_or=_is_or_window(window),
            is_tray=bool(getattr(window, "_is_tray", False)),
            fullscreen=bool(getattr(window, "_fullscreen", False)),
            maximized=bool(getattr(window, "_maximized", False)),
            iconified=bool(getattr(window, "_iconified", False)),
            gtk_resizable=gtk_res,
            size_constraints=getattr(window, "size_constraints", None),
            metadata=getattr(window, "_metadata", None),
        )

    def _schedule_send_configure(window):
        if getattr(window, "_pvm_cfg_idle_scheduled", False):
            return
        if not hasattr(window, "send_configure_event"):
            return
        try:
            from xpra.os_util import gi_import
            GLib = gi_import("GLib")
        except Exception:
            return
        window._pvm_cfg_idle_scheduled = True

        def _fire():
            window._pvm_cfg_idle_scheduled = False
            if window in _live_windows and hasattr(window, "send_configure_event"):
                try:
                    window.send_configure_event()
                except Exception:
                    pass
            return False

        GLib.idle_add(_fire)

    def clamp_realized_window(window):
        if getattr(window, "_pvm_in_clamp", False) or not _is_client_window_clampable(window):
            return False
        hwnd = _window_hwnd(window)
        workarea = _workarea_for_hwnd(hwnd)
        if not workarea:
            return False
        gscale = max(1, int((window.get_scale_factor() if hasattr(window, "get_scale_factor") else 1) or 1))
        cur_size = getattr(window, "_size", None)
        if not cur_size or len(cur_size) < 2:
            return False
        pos = None
        if hasattr(window, "get_position"):
            try:
                pos = window.get_position()
            except Exception:
                pos = getattr(window, "_pos", None)
        frame = _hwnd_visible_frame_extents(window, hwnd)
        min_sz = _window_min_client_size(window, gscale)
        new_pos, (nw, nh), size_changed, pos_changed = clamp_window_geometry_to_workarea(
            pos, cur_size, workarea, frame, min_sz, gscale
        )
        if not size_changed and not pos_changed:
            return False
        window._pvm_in_clamp = True
        try:
            if size_changed:
                orig_resize = getattr(type(window), "_pvm_orig_resize", None)
                if callable(orig_resize):
                    orig_resize(window, nw, nh)
                elif hasattr(window, "resize"):
                    window.resize(nw, nh)
                else:
                    window._size = (nw, nh)
            if pos_changed and new_pos is not None and hasattr(window, "move"):
                window.move(int(new_pos[0]), int(new_pos[1]))
        finally:
            window._pvm_in_clamp = False
        if size_changed:
            _schedule_send_configure(window)
        return True

    def _schedule_reclamp_all():
        global _reclamp_timer_id
        if _reclamp_timer_id:
            return
        try:
            from xpra.os_util import gi_import
            GLib = gi_import("GLib")
        except Exception:
            return

        def _run():
            global _reclamp_timer_id
            _reclamp_timer_id = 0
            for w in list(_live_windows):
                try:
                    if _is_or_window(w):
                        sync_popup_zorder(w)
                    else:
                        clamp_realized_window(w)
                except Exception:
                    pass
            return False

        _reclamp_timer_id = GLib.timeout_add(100, _run)

    def install_window_geometry_hooks(cls):
        if cls is None or getattr(cls, "_pvm_geom_hooked", False):
            return False
        orig_setup = getattr(cls, "setup_window", None)
        orig_move_resize = getattr(cls, "move_resize", None)
        orig_resize = getattr(cls, "resize", None)
        if not (callable(orig_setup) and callable(orig_move_resize) and callable(orig_resize)):
            return False

        cls._pvm_orig_setup_window = orig_setup
        cls._pvm_orig_move_resize = orig_move_resize
        cls._pvm_orig_resize = orig_resize

        def _pvm_setup_window(self, *args):
            if _is_client_window_clampable(self) and getattr(self, "_size", None):
                gscale = max(1, int((self.get_scale_factor() if hasattr(self, "get_scale_factor") else 1) or 1))
                raw_pos = getattr(self, "_requested_position", None) or getattr(self, "_pos", None)
                px = int(raw_pos[0]) * gscale if raw_pos else 0
                py = int(raw_pos[1]) * gscale if raw_pos else 0
                workarea = _workarea_for_point(px, py)
                if workarea:
                    decorated = bool(self.get_decorated()) if hasattr(self, "get_decorated") else True
                    frame = _estimate_decorated_frame_extents(96 * gscale) if decorated else (0, 0, 0, 0)
                    min_sz = _window_min_client_size(self, gscale)
                    adj_pos = self.adjusted_position(*raw_pos) if (raw_pos and hasattr(self, "adjusted_position")) else raw_pos
                    new_pos, new_sz, sz_chg, pos_chg = clamp_window_geometry_to_workarea(
                        adj_pos, self._size, workarea, frame, min_sz, gscale
                    )
                    if sz_chg:
                        self._size = new_sz
                        args = (new_sz[0], new_sz[1]) if len(args) >= 2 else args
                    if pos_chg and new_pos is not None:
                        self._pos = new_pos
                        if getattr(self, "_requested_position", None):
                            self._requested_position = new_pos
            return orig_setup(self, *args)

        def _pvm_move_resize(self, x, y, w, h, resize_counter=-1):
            if not getattr(self, "_pvm_in_clamp", False) and _is_client_window_clampable(self):
                hwnd = _window_hwnd(self)
                workarea = _workarea_for_hwnd(hwnd)
                if workarea:
                    gscale = max(1, int((self.get_scale_factor() if hasattr(self, "get_scale_factor") else 1) or 1))
                    frame = _hwnd_visible_frame_extents(self, hwnd)
                    min_sz = _window_min_client_size(self, gscale)
                    new_pos, (nw, nh), sz_chg, pos_chg = clamp_window_geometry_to_workarea(
                        (x, y), (w, h), workarea, frame, min_sz, gscale
                    )
                    if pos_chg and new_pos is not None:
                        x, y = new_pos
                    if sz_chg:
                        w, h = nw, nh
                        res = orig_move_resize(self, x, y, w, h, resize_counter)
                        _schedule_send_configure(self)
                        return res
            return orig_move_resize(self, x, y, w, h, resize_counter)

        def _pvm_resize(self, w, h, resize_counter=0, force=False):
            if not getattr(self, "_pvm_in_clamp", False) and _is_client_window_clampable(self):
                hwnd = _window_hwnd(self)
                workarea = _workarea_for_hwnd(hwnd)
                if workarea:
                    gscale = max(1, int((self.get_scale_factor() if hasattr(self, "get_scale_factor") else 1) or 1))
                    frame = _hwnd_visible_frame_extents(self, hwnd)
                    min_sz = _window_min_client_size(self, gscale)
                    _np, (nw, nh), sz_chg, _pc = clamp_window_geometry_to_workarea(
                        None, (w, h), workarea, frame, min_sz, gscale
                    )
                    if sz_chg:
                        res = orig_resize(self, nw, nh, resize_counter, force)
                        _schedule_send_configure(self)
                        return res
            return orig_resize(self, w, h, resize_counter, force)

        cls.setup_window = _pvm_setup_window
        cls.move_resize = _pvm_move_resize
        cls.resize = _pvm_resize
        cls._pvm_geom_hooked = True
        return True

    def _install_client_screen_hook(cls):
        if cls is None or getattr(cls, "_pvm_screen_hooked", False):
            return False
        orig = getattr(cls, "screen_size_changed", None)
        if not callable(orig):
            return False

        def _pvm_screen_size_changed(self, *args, **kwargs):
            res = orig(self, *args, **kwargs)
            _schedule_reclamp_all()
            return res

        cls.screen_size_changed = _pvm_screen_size_changed
        cls._pvm_screen_hooked = True
        return True

    def _install_client_cursor_hook(cls):
        if cls is None or getattr(cls, "_pvm_cursor_hooked", False):
            return False
        orig = getattr(cls, "set_windows_cursor", None)
        if not callable(orig):
            return False

        def _pvm_set_windows_cursor(self, windows, cursor_data):
            win_list = tuple(windows)
            for w in win_list:
                try:
                    w._pvm_cursor_data = cursor_data
                except Exception:
                    pass
            res = orig(self, win_list, cursor_data)
            for w in win_list:
                try:
                    if _window_should_show_appstarting(w):
                        _refresh_window_cursor_if_hovered(w, only_when_appstarting=True)
                except Exception:
                    pass
            return res

        cls.set_windows_cursor = _pvm_set_windows_cursor
        cls._pvm_cursor_hooked = True
        return True

    def _clear_hwnd_touches(hwnd):
        if not hwnd:
            return False
        stale = [k for k in _active_native_touches if k[0] == hwnd]
        for k in stale:
            _active_native_touches.discard(k)
        return bool(stale)

    def _window_uses_ulw(window):
        if bool(getattr(window, "_window_alpha", False) or getattr(window, "_has_alpha", False)):
            return True
        meta = getattr(window, "_metadata", None)
        if meta is not None:
            if hasattr(meta, "boolget"):
                return bool(meta.boolget("has-alpha", False))
            if isinstance(meta, dict):
                return bool(meta.get("has-alpha", False))
        return False

    def _apply_pass_input(window, hwnd, passthru):
        if not hwnd:
            return
        ex = int(_get_window_long_ptr(hwnd, _GWL_EXSTYLE))
        flag = bool(passthru)
        if flag and not hasattr(window, "_pvm_orig_layered"):
            window._pvm_orig_layered = bool(ex & _WS_EX_LAYERED)
        new_ex, need_lwa, next_applied = compute_pass_input_exstyle(
            ex,
            flag,
            _window_uses_ulw(window),
            bool(getattr(window, "_pvm_orig_layered", False)),
            bool(getattr(window, "_pvm_pass_input_applied", False)),
        )
        if new_ex != ex:
            _set_window_long_ptr(hwnd, _GWL_EXSTYLE, new_ex)
        if need_lwa:
            _user32.SetLayeredWindowAttributes(hwnd, 0, 255, _LWA_ALPHA)
        window._pvm_pass_input_applied = next_applied

    def on_pass_input_metadata(window, passthru):
        from xpra.platform.win32.gui import get_window_handle
        hwnd = getattr(window, "_pvm_touch_hwnd", None) or get_window_handle(window)
        if hwnd:
            _apply_pass_input(window, hwnd, bool(passthru))

    def _attach_window_touch(window):
        from xpra.os_util import gi_import
        from xpra.platform.win32.gui import get_window_handle

        mode = _normalize_mode(os.environ.get("PVM_TOUCH", "scroll"))
        hooks = getattr(window, "win32hooks", None)
        hwnd = getattr(hooks, "hwnd", None) or get_window_handle(window)
        if not hooks or not hwnd:
            return
        if getattr(window, "_pvm_touch_hwnd", None) == hwnd:
            return
        cleanup_window(window)
        window._pvm_touch_hwnd = hwnd

        if mode != "mouse" and hasattr(_user32, "SetWindowFeedbackSetting"):
            off = ctypes.c_int(0)
            for fb in (_FEEDBACK_TOUCH_RIGHTTAP, _FEEDBACK_TOUCH_PRESSANDHOLD):
                try:
                    _user32.SetWindowFeedbackSetting(hwnd, fb, 0, ctypes.sizeof(off), ctypes.byref(off))
                except Exception:
                    pass

        GLib = gi_import("GLib")

        def _client_phys_to_pointer_data(x_phys, y_phys):
            gscale = window.get_scale_factor() if hasattr(window, "get_scale_factor") else 1
            if not gscale:
                gscale = 1
            rx = round(x_phys / gscale)
            ry = round(y_phys / gscale)
            gdk_win = window.get_window() if hasattr(window, "get_window") else None
            if gdk_win is not None:
                _, ox, oy = gdk_win.get_origin()
            else:
                ox, oy = window.get_position()
            return window.adjusted_pointer_data(ox + rx, oy + ry, rx, ry)

        def _pointer_ready():
            c = getattr(window, "_client", None)
            if c is None:
                return None
            if getattr(c, "readonly", False) or getattr(c, "server_readonly", False) or not getattr(c, "server_pointer", True):
                return None
            return c

        def _mods(ctrl=False):
            c = getattr(window, "_client", None)
            mods = list(c.get_current_modifiers()) if c and hasattr(c, "get_current_modifiers") else []
            if ctrl and "control" not in mods:
                mods.append("control")
            return mods

        def _wid():
            if hasattr(window, "get_mouse_event_wid"):
                return window.get_mouse_event_wid()
            return window.wid

        def _send_click(btn, x, y):
            c = _pointer_ready()
            if c is None:
                return
            ptr = _client_phys_to_pointer_data(x, y)
            mods = _mods(False)
            wid = _wid()
            c.send_mouse_position(0, wid, ptr, mods, ())
            c.send_button(0, wid, btn, True, ptr, mods, [btn], {})
            c.send_button(0, wid, btn, False, ptr, mods, (), {})

        def _send_button(btn, pressed, x, y, ctrl):
            c = _pointer_ready()
            if c is None:
                return
            ptr = _client_phys_to_pointer_data(x, y)
            mods = _mods(ctrl)
            btns = [btn] if (pressed and btn <= 3) else ()
            c.send_button(0, _wid(), btn, pressed, ptr, mods, btns, {})

        def _send_motion(x, y, b1):
            c = _pointer_ready()
            if c is None:
                return
            ptr = _client_phys_to_pointer_data(x, y)
            mods = _mods(False)
            c.send_mouse_position(0, _wid(), ptr, mods, [1] if b1 else ())

        def _on_touch_tap(now_s):
            window._pvm_last_touch_tap = now_s

        def _schedule(delay_ms, fn):
            return GLib.timeout_add(max(1, int(delay_ms)), fn)

        def _cancel(tid):
            try:
                GLib.source_remove(tid)
            except Exception:
                pass

        def _server_has_native_touch():
            return client_has_native_touch(_pointer_ready())

        def _client_phys_to_server_xy100(x_phys, y_phys):
            gscale = (window.get_scale_factor() if hasattr(window, "get_scale_factor") else 1) or 1
            rx = x_phys / float(gscale)
            ry = y_phys / float(gscale)
            gdk_win = window.get_window() if hasattr(window, "get_window") else None
            if gdk_win is not None:
                _, ox, oy = gdk_win.get_origin()
            else:
                ox, oy = window.get_position()
            gx = ox + rx
            gy = oy + ry
            woff = getattr(window, "window_offset", None)
            if woff:
                gx -= woff[0]
                gy -= woff[1]
            c = getattr(window, "_client", None)
            xscale = getattr(window, "_xscale", None) or (getattr(c, "xscale", 1) if c is not None else 1) or 1
            yscale = getattr(window, "_yscale", None) or (getattr(c, "yscale", 1) if c is not None else 1) or 1
            return int(round((gx / float(xscale)) * 100.0)), int(round((gy / float(yscale)) * 100.0))

        def _send_touch(op, pid, x, y, is_tap):
            c = _pointer_ready()
            if c is None:
                return
            sx100, sy100 = _client_phys_to_server_xy100(x, y) if op != 4 else (0, 0)
            pkt = ["pvm-touch", int(op), int(pid), int(_wid()), sx100, sy100, 1 if is_tap else 0]
            send_touch_packet(c, pkt)

        dbl_s = (_user32.GetDoubleClickTime() or 500) / 1000.0
        dbl_px = max(_user32.GetSystemMetrics(_SM_CXDOUBLECLK), _user32.GetSystemMetrics(_SM_CYDOUBLECLK), 16)
        native = NativeTouchForwarder(
            mode=mode,
            dpi_scale=_window_dpi_scale(hwnd),
            double_click_time=dbl_s,
            double_click_dist=dbl_px,
            send_touch=_send_touch,
            on_touch_tap=_on_touch_tap,
        )
        window._pvm_touch_native = native

        ctl = TouchController(
            mode=mode,
            dpi_scale=_window_dpi_scale(hwnd),
            double_click_time=dbl_s,
            double_click_dist=dbl_px,
            send_click=_send_click,
            send_button=_send_button,
            send_motion=_send_motion,
            on_touch_tap=_on_touch_tap,
            schedule_timer=_schedule,
            cancel_timer=_cancel,
        )
        window._pvm_touch_ctl = ctl

        def _on_wm_pointer(h, msg, wparam, _lparam):
            global _last_native_touch_time
            if mode == "mouse":
                return None
            use_native = _server_has_native_touch()
            target = native if use_native else ctl
            if msg == _WM_POINTERCAPTURECHANGED:
                if use_native and _clear_hwnd_touches(h):
                    _last_native_touch_time = monotonic()
                native.reset()
                ctl.on_capture_changed(wparam & 0xFFFF)
                return 0
            pid = wparam & 0xFFFF
            pi = _POINTER_INFO()
            if not _user32.GetPointerInfo(pid, ctypes.byref(pi)) or pi.pointerType != _PT_TOUCH:
                return None
            pt = wintypes.POINT(pi.ptPixelLocation.x, pi.ptPixelLocation.y)
            if not _user32.ScreenToClient(h, ctypes.byref(pt)):
                return None
            if msg == _WM_POINTERDOWN:
                if use_native:
                    _active_native_touches.add((h, pid))
                    _last_native_touch_time = monotonic()
                if not getattr(window, "_override_redirect", False) and _user32.GetForegroundWindow() != h:
                    try:
                        _user32.SetForegroundWindow(h)
                        _user32.SetFocus(h)
                    except Exception:
                        pass
                dpi = _window_dpi_scale(h)
                native.dpi_scale = dpi
                ctl.dpi_scale = dpi
                return target.on_pointer_down(pid, pt.x, pt.y)
            if msg == _WM_POINTERUPDATE:
                if use_native:
                    _last_native_touch_time = monotonic()
                return target.on_pointer_update(pid, pt.x, pt.y)
            if msg == _WM_POINTERUP:
                if use_native:
                    _active_native_touches.discard((h, pid))
                    _last_native_touch_time = monotonic()
                return target.on_pointer_up(pid, pt.x, pt.y)
            return None

        def _on_wm_mouse(_h, msg, _wparam, _lparam):
            global _last_native_touch_time
            if mode == "mouse" or not _server_has_native_touch():
                return None
            extra = int(_user32.GetMessageExtraInfo()) & 0xFFFFFFFF
            now_s = monotonic()
            if is_touch_synthesized_mouse(msg, extra, len(_active_native_touches), now_s, _last_native_touch_time):
                return 0
            if msg != WM_MOUSEMOVE:
                _last_native_touch_time = 0.0
            return None

        def _on_wm_display_or_dpi(_h, _msg, _wparam, _lparam):
            _schedule_reclamp_all()
            return None

        def _on_wm_setfocus(_h, _msg, _wparam, _lparam):
            if not _is_or_window(window) and not getattr(window, "_is_tray", False):
                c = getattr(window, "_client", None)
                if c is not None:
                    c._pvm_last_normal_win = window
            return None

        def _on_wm_nchittest(h, msg, wparam, lparam):
            if mode == "off" or _is_or_window(window) or not _is_client_window_clampable(window):
                return None
            if hasattr(window, "get_decorated"):
                try:
                    if not window.get_decorated():
                        return None
                except Exception:
                    return None
            oldwp = getattr(hooks, "_oldwndproc", None)
            if not oldwp:
                return None
            orig_ht = int(_user32.CallWindowProcW(oldwp, h, msg, wparam, lparam))
            if orig_ht not in (HTCLIENT, HTLEFT, HTRIGHT, HTBOTTOM):
                return orig_ht
            extra = int(_user32.GetMessageExtraInfo()) & 0xFFFFFFFF
            is_touch_ctx = (
                (extra & TOUCH_EXTRA_MASK) == TOUCH_EXTRA_SIG
                or _slate_mode_cache.is_slate_mode()
                or bool(_active_native_touches)
                or (_last_native_touch_time > 0.0 and (monotonic() - _last_native_touch_time) < 1.0)
            )
            if not should_check_nchittest_corners(orig_ht, is_touch_ctx):
                return orig_ht
            sx = ctypes.c_int16(lparam & 0xFFFF).value
            sy = ctypes.c_int16((lparam >> 16) & 0xFFFF).value
            ext = wintypes.RECT()
            if _dwmapi.DwmGetWindowAttribute(h, _DWMWA_EXTENDED_FRAME_BOUNDS, ctypes.byref(ext), ctypes.sizeof(ext)) != 0:
                if not _user32.GetWindowRect(h, ctypes.byref(ext)):
                    return orig_ht
            ext_rect = (ext.left, ext.top, ext.right, ext.bottom)
            cli = wintypes.RECT()
            pt = wintypes.POINT(0, 0)
            client_rect = None
            if _user32.GetClientRect(h, ctypes.byref(cli)) and _user32.ClientToScreen(h, ctypes.byref(pt)):
                client_rect = (pt.x, pt.y, pt.x + cli.right, pt.y + cli.bottom)
            return remap_corner_nchittest(
                orig_ht, sx, sy, ext_rect, client_rect, _window_dpi_scale(h), is_touch_ctx
            )

        def _on_wm_setcursor(h, msg, wparam, lparam):
            ht = int(lparam) & 0xFFFF
            if ht == HTCLIENT:
                if _window_should_show_appstarting(window):
                    hcur = _get_in_app_progress_cursor()
                    if hcur:
                        if _user32.GetCursor() != hcur:
                            _user32.SetCursor(hcur)
                        return 1
                return None
            if ht in _TITLEBAR_HT:
                client = getattr(window, "_client", None)
                busy = bool(getattr(client, "_pvm_busy", False) if client is not None else getattr(window, "_pvm_busy", False))
                if busy:
                    oldwp = getattr(hooks, "_oldwndproc", None)
                    if oldwp:
                        _user32.CallWindowProcW(oldwp, h, msg, wparam, lparam)
                    hcur = _get_appstarting_cursor()
                    if hcur:
                        if _user32.GetCursor() != hcur:
                            _user32.SetCursor(hcur)
                        return 1
                return None
            return None

        for msg in (_WM_POINTERDOWN, _WM_POINTERUPDATE, _WM_POINTERUP, _WM_POINTERCAPTURECHANGED):
            _chain_window_hook(hooks, msg, _on_wm_pointer)
        for msg in (WM_MOUSEMOVE, WM_LBUTTONDOWN, WM_LBUTTONUP, WM_RBUTTONDOWN, WM_RBUTTONUP):
            _chain_window_hook(hooks, msg, _on_wm_mouse)
        for msg in (_WM_DISPLAYCHANGE, _WM_DPICHANGED, _WM_SETTINGCHANGE):
            _chain_window_hook(hooks, msg, _on_wm_display_or_dpi)
        _chain_window_hook(hooks, _WM_SETFOCUS, _on_wm_setfocus)
        if not getattr(window, "_is_tray", False):
            _chain_window_hook(hooks, _WM_SETCURSOR, _on_wm_setcursor)
        if not _is_or_window(window):
            _chain_window_hook(hooks, _WM_NCHITTEST, _on_wm_nchittest)

        if _is_or_window(window):
            ex = int(_get_window_long_ptr(hwnd, _GWL_EXSTYLE))
            if not (ex & _WS_EX_NOACTIVATE):
                _set_window_long_ptr(hwnd, _GWL_EXSTYLE, ex | _WS_EX_NOACTIVATE)
            _chain_window_hook(hooks, _WM_POINTERACTIVATE, lambda *_a: _PA_NOACTIVATE)
            _chain_window_hook(hooks, _WM_MOUSEACTIVATE, lambda *_a: _MA_NOACTIVATE)
            window._focus = lambda *_a, **_k: False
            window._unfocus = lambda *_a, **_k: False

            def _on_popup_windowposchanging(h, _msg, _wparam, lparam):
                if getattr(window, "_pvm_in_zorder_sync", False) or not lparam:
                    return None
                wp = ctypes.cast(lparam, ctypes.POINTER(_WINDOWPOS)).contents
                if wp.flags & SWP_NOZORDER:
                    wp.flags |= SWP_NOACTIVATE | SWP_NOOWNERZORDER
                    return None
                anchor_win, root_owner_win = _resolve_popup_owner(window)
                window._pvm_anchor_win = anchor_win
                window._pvm_root_owner_win = root_owner_win
                anchor_hwnd = _window_hwnd(anchor_win)
                root_owner_hwnd = _window_hwnd(root_owner_win) or anchor_hwnd
                keep_above = bool(getattr(root_owner_win, "_above", False)) if root_owner_win is not None else False
                if anchor_hwnd and _user32.IsWindow(anchor_hwnd):
                    cur_parent = int(_get_window_long_ptr(h, _GWLP_HWNDPARENT) or 0)
                    if cur_parent != anchor_hwnd:
                        _set_window_long_ptr(h, _GWLP_HWNDPARENT, anchor_hwnd)
                cur_ex = int(_get_window_long_ptr(h, _GWL_EXSTYLE))
                popup_topmost = bool(cur_ex & _WS_EX_TOPMOST)
                pop_set = _owner_popup_hwnds(root_owner_win, root_owner_hwnd)
                chain = _collect_z_above_chain(anchor_hwnd, root_owner_hwnd, pop_set) if anchor_hwnd else ()
                target_after, need_demote = compute_popup_insert_after(
                    h, anchor_hwnd, chain, popup_topmost, keep_above
                )
                new_ins, new_flags = rewrite_popup_windowpos(
                    wp.hwndInsertAfter, wp.flags, target_after, popup_topmost, keep_above
                )
                wp.hwndInsertAfter = int(new_ins)
                wp.flags = int(new_flags)
                if need_demote and target_after and target_after > 0:
                    GLib.idle_add(lambda: (sync_popup_zorder(window), False)[1])
                return None

            _chain_window_hook(hooks, _WM_WINDOWPOSCHANGING, _on_popup_windowposchanging)
            sync_popup_zorder(window)
        else:
            c = getattr(window, "_client", None)
            if c is not None and not getattr(window, "_is_tray", False):
                c._pvm_last_normal_win = window
            clamp_realized_window(window)

        meta = getattr(window, "_metadata", None)
        if meta and meta.get("pvm-pass-input"):
            _apply_pass_input(window, hwnd, True)

    def _register_busy_packet_handlers(client):
        if client is None or getattr(client, "_pvm_busy_handlers_registered", False):
            return
        add_fn = getattr(client, "add_packet_handler", None)
        if not callable(add_fn):
            return
        try:
            add_fn(
                "pvm-busy",
                lambda pkt: _set_client_busy(client, bool(pkt[1]) if len(pkt) > 1 else False),
                True,
            )
            add_fn(
                "pvm-progress-cursor",
                lambda pkt: _on_progress_cursor_packet(client, pkt),
                True,
            )
            client._pvm_busy_handlers_registered = True
        except Exception as e:
            print("pvm: register busy packet handlers: %s" % e, file=sys.stderr)

    def _install_client_busy_hooks(cls):
        if cls is None or getattr(cls, "_pvm_busy_hooked", False):
            return False
        orig_get_caps = getattr(cls, "get_caps", None)
        if callable(orig_get_caps):
            def _pvm_get_caps(self, *args, **kwargs):
                caps = orig_get_caps(self, *args, **kwargs)
                if isinstance(caps, dict):
                    caps["pvm.busy"] = True
                return caps

            cls.get_caps = _pvm_get_caps

        orig_make_hello = getattr(cls, "make_hello", None)
        if callable(orig_make_hello):
            def _pvm_make_hello(self, *args, **kwargs):
                caps = orig_make_hello(self, *args, **kwargs)
                if isinstance(caps, dict):
                    caps["pvm.busy"] = True
                return caps

            cls.make_hello = _pvm_make_hello

        orig_init_handlers = getattr(cls, "init_authenticated_packet_handlers", None)
        if callable(orig_init_handlers):
            def _pvm_init_handlers(self, *args, **kwargs):
                res = orig_init_handlers(self, *args, **kwargs)
                _register_busy_packet_handlers(self)
                return res

            cls.init_authenticated_packet_handlers = _pvm_init_handlers

        orig_cleanup = getattr(cls, "cleanup", None)
        if callable(orig_cleanup):
            def _pvm_cleanup(self, *args, **kwargs):
                _stop_cursor_feedback()
                _destroy_xfce_progress_cursor()
                return orig_cleanup(self, *args, **kwargs)

            cls.cleanup = _pvm_cleanup

        cls._pvm_busy_hooked = True
        return True

    def _install_xpra_client_hooks():
        import importlib
        for mod_name, cls_name in (
            ("xpra.client.subsystem.pointer", "PointerClient"),
            ("xpra.client.subsystem.window.manager", "WindowManagerClient"),
            ("xpra.client.gui.ui_client_base", "UIXpraClient"),
        ):
            try:
                mod = importlib.import_module(mod_name)
                cls = getattr(mod, cls_name, None)
                install_client_capability_hook(cls)
                _install_client_busy_hooks(cls)
            except ImportError:
                pass
            except Exception as e:
                print("pvm: hook %s.%s: %s" % (mod_name, cls_name, e), file=sys.stderr)

    _install_xpra_client_hooks()

    def setup_window(window):
        c = getattr(window, "_client", None)
        if c is not None:
            install_client_capability_hook(type(c))
            _install_client_busy_hooks(type(c))
            _register_busy_packet_handlers(c)
            _install_client_screen_hook(type(c))
            _install_client_cursor_hook(type(c))
        install_window_geometry_hooks(type(window))
        if getattr(window, "_pvm_touch_setup", False):
            return
        window._pvm_touch_setup = True
        _live_windows.add(window)
        if hasattr(window, "connect_after"):
            window.connect_after("realize", lambda _w: _attach_window_touch(window))
            window.connect_after(
                "map-event",
                lambda _w, _e: (
                    sync_popup_zorder(window) if _is_or_window(window) else clamp_realized_window(window),
                    False,
                )[1],
            )
        if hasattr(window, "connect"):
            window.connect("unrealize", lambda _w: cleanup_window(window))
        if hasattr(window, "get_realized") and window.get_realized():
            _attach_window_touch(window)

    def cleanup_window(window):
        _live_windows.discard(window)
        hwnd = getattr(window, "_pvm_touch_hwnd", None)
        _clear_hwnd_touches(hwnd)
        if hwnd and _is_or_window(window) and _user32.IsWindow(hwnd):
            try:
                if int(_get_window_long_ptr(hwnd, _GWLP_HWNDPARENT) or 0) != 0:
                    _set_window_long_ptr(hwnd, _GWLP_HWNDPARENT, 0)
            except Exception:
                pass
        native = getattr(window, "_pvm_touch_native", None)
        if native is not None:
            native.release_active()
            window._pvm_touch_native = None
        ctl = getattr(window, "_pvm_touch_ctl", None)
        if ctl is not None:
            ctl.reset()
            window._pvm_touch_ctl = None
        window._pvm_touch_hwnd = None
        window._pvm_anchor_win = None
        window._pvm_root_owner_win = None

    def on_busy_metadata(window, busy):
        flag = bool(busy)
        client = getattr(window, "_client", None)
        window._pvm_busy = flag
        _set_client_busy(client, flag)

    def on_ime_metadata(window, ime_state):
        if not ime_state or not ime_state[0]:
            return
        if _normalize_mode(os.environ.get("PVM_TOUCH", "scroll")) == "off":
            return
        last_tap = getattr(window, "_pvm_last_touch_tap", 0.0)
        if not last_tap or (monotonic() - last_tap) > 0.45:
            return
        window._pvm_last_touch_tap = 0.0
        if _should_auto_invoke_touch_keyboard() and not _is_touch_keyboard_visible():
            _show_touch_keyboard()

else:
    def setup_window(_window):
        pass

    def cleanup_window(_window):
        pass

    def on_ime_metadata(_window, _ime_state):
        pass

    def on_pass_input_metadata(_window, _passthru):
        pass

    def on_window_above_changed(_window):
        pass

    def on_busy_metadata(_window, _busy):
        pass
