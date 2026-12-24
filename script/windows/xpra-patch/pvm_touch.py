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
import sys
from time import monotonic

VALID_MODES = ("scroll", "mouse", "off")


def _normalize_mode(mode):
    m = (mode or "scroll").strip().lower()
    return m if m in VALID_MODES else "scroll"


class NativeTouchForwarder:
    """Forwards client-area PT_TOUCH contacts directly to the guest X server
    as XInput 2.2 XIDirectTouch events via Xpra's 'pvm-touch' packet."""

    TAP_MAX_S = 0.350

    def __init__(
        self,
        mode="scroll",
        dpi_scale=1.0,
        send_touch=None,
        on_touch_tap=None,
        clock=monotonic,
    ):
        self.mode = _normalize_mode(mode)
        self.dpi_scale = max(0.5, float(dpi_scale or 1.0))
        self._send_touch = send_touch or (lambda _op, _pid, _x, _y, _tap: None)
        self._on_touch_tap = on_touch_tap or (lambda _t: None)
        self._clock = clock
        self._active = {}  # pid -> [x0, y0, t0, moved]

    def _slop(self):
        return 10.0 * self.dpi_scale

    def reset(self):
        if self._active:
            self._active.clear()
            self._send_touch(4, 0, 0.0, 0.0, False)

    def on_pointer_down(self, pid, x, y, now_s=None):
        if self.mode == "mouse":
            return None
        if self.mode == "off":
            self.reset()
            return 0
        if now_s is None:
            now_s = self._clock()
        if self._active:
            for st in self._active.values():
                st[3] = True
        self._active[pid] = [x, y, now_s, len(self._active) > 0]
        self._send_touch(1, pid, x, y, False)
        return 0

    def on_pointer_update(self, pid, x, y, now_s=None):
        if self.mode == "mouse":
            return None
        if self.mode == "off":
            return 0
        st = self._active.get(pid)
        if st is None:
            return 0
        if not st[3] and math.hypot(x - st[0], y - st[1]) > self._slop():
            st[3] = True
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
        if is_tap:
            self._on_touch_tap(now_s)
        self._send_touch(3, pid, x, y, is_tap)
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
    _WM_POINTERCAPTURECHANGED = 0x024C
    _PT_TOUCH = 2

    _FEEDBACK_TOUCH_RIGHTTAP = 2
    _FEEDBACK_TOUCH_PRESSANDHOLD = 9
    _SM_CXDOUBLECLK = 36
    _SM_CYDOUBLECLK = 37
    _SM_CONVERTIBLESLATEMODE = 0x2003
    _DWMWA_CLOAKED = 14
    _PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
    _CLSCTX_LOCAL_SERVER = 4
    _COINIT_APARTMENTTHREADED = 0x2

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

    class _GUID(ctypes.Structure):
        _fields_ = [
            ("Data1", wintypes.DWORD),
            ("Data2", wintypes.WORD),
            ("Data3", wintypes.WORD),
            ("Data4", ctypes.c_ubyte * 8),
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
    _user32.GetWindowRect.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.RECT)]
    _user32.GetWindowRect.restype = wintypes.BOOL
    _user32.GetClassNameW.argtypes = [wintypes.HWND, wintypes.LPWSTR, ctypes.c_int]
    _user32.GetClassNameW.restype = ctypes.c_int
    _user32.GetWindowThreadProcessId.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.DWORD)]
    _user32.GetWindowThreadProcessId.restype = wintypes.DWORD
    _WNDENUMPROC = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.HWND, wintypes.LPARAM)
    _user32.EnumWindows.argtypes = [_WNDENUMPROC, wintypes.LPARAM]
    _user32.EnumWindows.restype = wintypes.BOOL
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

    def _should_auto_invoke_touch_keyboard():
        if _user32.GetSystemMetrics(_SM_CONVERTIBLESLATEMODE) == 0:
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
            c = _pointer_ready()
            caps = getattr(c, "server_capabilities", None) if c is not None else None
            return bool(caps and caps.boolget("pvm.touch", False))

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
            xscale = (getattr(c, "xscale", 1) if c is not None else 1) or 1
            yscale = (getattr(c, "yscale", 1) if c is not None else 1) or 1
            return int(round((gx / float(xscale)) * 100.0)), int(round((gy / float(yscale)) * 100.0))

        def _send_touch(op, pid, x, y, is_tap):
            c = _pointer_ready()
            if c is None:
                return
            sx100, sy100 = _client_phys_to_server_xy100(x, y) if op != 4 else (0, 0)
            pkt = ["pvm-touch", int(op), int(pid), int(_wid()), sx100, sy100, 1 if is_tap else 0]
            if hasattr(c, "send_positional"):
                c.send_positional(pkt)
            else:
                c.send(*pkt)

        native = NativeTouchForwarder(
            mode=mode,
            dpi_scale=_window_dpi_scale(hwnd),
            send_touch=_send_touch,
            on_touch_tap=_on_touch_tap,
        )
        window._pvm_touch_native = native

        dbl_s = (_user32.GetDoubleClickTime() or 500) / 1000.0
        dbl_px = max(_user32.GetSystemMetrics(_SM_CXDOUBLECLK), _user32.GetSystemMetrics(_SM_CYDOUBLECLK), 16)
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
            if mode == "mouse":
                return None
            use_native = _server_has_native_touch()
            target = native if use_native else ctl
            if msg == _WM_POINTERCAPTURECHANGED:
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
                return target.on_pointer_update(pid, pt.x, pt.y)
            if msg == _WM_POINTERUP:
                return target.on_pointer_up(pid, pt.x, pt.y)
            return None

        for msg in (_WM_POINTERDOWN, _WM_POINTERUPDATE, _WM_POINTERUP, _WM_POINTERCAPTURECHANGED):
            hooks.add_window_event_handler(msg, _on_wm_pointer)

    def setup_window(window):
        if getattr(window, "_pvm_touch_setup", False):
            return
        window._pvm_touch_setup = True
        if hasattr(window, "connect_after"):
            window.connect_after("realize", lambda _w: _attach_window_touch(window))
        if hasattr(window, "connect"):
            window.connect("unrealize", lambda _w: cleanup_window(window))
        if hasattr(window, "get_realized") and window.get_realized():
            _attach_window_touch(window)

    def cleanup_window(window):
        native = getattr(window, "_pvm_touch_native", None)
        if native is not None:
            native.reset()
            window._pvm_touch_native = None
        ctl = getattr(window, "_pvm_touch_ctl", None)
        if ctl is not None:
            ctl.reset()
            window._pvm_touch_ctl = None
        window._pvm_touch_hwnd = None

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
