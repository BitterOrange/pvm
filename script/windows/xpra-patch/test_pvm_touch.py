import unittest

import pvm_touch
from pvm_touch import NativeTouchForwarder, TouchController


class FakeClock:
    def __init__(self):
        self.now = 10.0
        self._next_id = 1
        self._timers = {}  # tid -> (fire_at_s, interval_ms, fn)

    def __call__(self):
        return self.now

    def schedule(self, delay_ms, fn):
        tid = self._next_id
        self._next_id += 1
        self._timers[tid] = (self.now + delay_ms / 1000.0, delay_ms, fn)
        return tid

    def cancel(self, tid):
        self._timers.pop(tid, None)

    def advance(self, seconds):
        target = self.now + seconds
        while True:
            due = [
                (fire_at, tid, interval_ms, fn)
                for tid, (fire_at, interval_ms, fn) in self._timers.items()
                if fire_at <= target + 1e-9
            ]
            if not due:
                break
            due.sort(key=lambda item: (item[0], item[1]))
            fire_at, tid, interval_ms, fn = due[0]
            self.now = fire_at
            self._timers.pop(tid, None)
            keep = fn()
            if keep:
                self._timers[tid] = (self.now + interval_ms / 1000.0, interval_ms, fn)
        self.now = target


class TouchHarness:
    def __init__(self, mode="scroll", dpi_scale=1.0):
        self.clock = FakeClock()
        self.events = []
        self.taps = []
        self.ctl = TouchController(
            mode=mode,
            dpi_scale=dpi_scale,
            double_click_time=0.5,
            double_click_dist=16.0,
            send_click=lambda b, x, y: self.events.append(("click", b, x, y)),
            send_button=lambda b, p, x, y, c: self.events.append(("btn", b, p, x, y, c)),
            send_motion=lambda x, y, b1: self.events.append(("move", x, y, b1)),
            on_touch_tap=lambda t: self.taps.append(t),
            schedule_timer=self.clock.schedule,
            cancel_timer=self.clock.cancel,
            clock=self.clock,
        )

    def down(self, pid, x, y):
        return self.ctl.on_pointer_down(pid, x, y, self.clock.now)

    def move(self, pid, x, y):
        return self.ctl.on_pointer_update(pid, x, y, self.clock.now)

    def up(self, pid, x, y):
        return self.ctl.on_pointer_up(pid, x, y, self.clock.now)

    def wheel_buttons(self):
        return [(e[1], e[5]) for e in self.events if e[0] == "btn" and e[2] is True and e[1] in (4, 5, 6, 7)]


class TestTouchController(unittest.TestCase):
    def test_single_tap_emits_left_click_and_tap_callback(self):
        h = TouchHarness()
        self.assertEqual(h.down(1, 100, 200), 0)
        h.clock.advance(0.08)
        self.assertEqual(h.up(1, 103, 202), 0)
        self.assertEqual(h.events, [("click", 1, 100, 200)])
        self.assertEqual(len(h.taps), 1)

    def test_double_tap_snaps_to_first_tap_coords(self):
        h = TouchHarness()
        h.down(1, 100, 200)
        h.clock.advance(0.05)
        h.up(1, 100, 200)

        h.clock.advance(0.20)
        h.down(2, 108, 206)
        h.clock.advance(0.05)
        h.up(2, 109, 207)

        self.assertEqual(h.events, [("click", 1, 100, 200), ("click", 1, 100, 200)])

    def test_immediate_pan_scrolls_naturally_and_coasts(self):
        h = TouchHarness()
        h.down(1, 200, 300)
        h.clock.advance(0.02)
        h.move(1, 200, 250)  # -50px (finger up -> scroll down = button 5)
        h.clock.advance(0.02)
        h.move(1, 200, 150)  # -100px more
        self.assertFalse(any(e[0] == "btn" and e[1] == 1 for e in h.events))
        self.assertTrue(all(b == 5 and not c for b, c in h.wheel_buttons()))
        before_coast = len(h.wheel_buttons())
        h.up(1, 200, 150)
        h.clock.advance(0.8)
        after_coast = len(h.wheel_buttons())
        self.assertGreater(after_coast, before_coast)

        # Horizontal right-to-left pan -> button 7
        h2 = TouchHarness()
        h2.down(1, 300, 200)
        h2.clock.advance(0.02)
        h2.move(1, 200, 200)
        self.assertTrue(all(b == 7 and not c for b, c in h2.wheel_buttons()))

        # Downward pan -> button 4
        h3 = TouchHarness()
        h3.down(1, 200, 200)
        h3.clock.advance(0.02)
        h3.move(1, 200, 300)
        self.assertTrue(all(b == 4 and not c for b, c in h3.wheel_buttons()))

    def test_tap_stops_coast_without_clicking_and_drag_resumes_pan(self):
        h = TouchHarness()
        h.down(1, 200, 400)
        h.clock.advance(0.02)
        h.move(1, 200, 250)
        h.up(1, 200, 250)
        h.clock.advance(0.05)

        clicks_before = [e for e in h.events if e[0] == "click"]
        h.down(2, 200, 250)  # stops coasting
        wheels_at_stop = len(h.wheel_buttons())
        h.clock.advance(0.05)
        h.up(2, 200, 250)
        h.clock.advance(0.5)
        self.assertEqual(len(h.wheel_buttons()), wheels_at_stop)
        self.assertEqual([e for e in h.events if e[0] == "click"], clicks_before)
        self.assertEqual(len(h.taps), 0)

    def test_short_hold_then_move_enters_drag_and_cancels_right_click(self):
        h = TouchHarness()
        h.down(1, 100, 100)
        h.clock.advance(0.28)
        h.move(1, 140, 100)
        h.clock.advance(0.40)  # past 550ms; right-click must NOT fire
        h.move(1, 180, 100)
        h.up(1, 180, 100)
        self.assertEqual(
            h.events,
            [
                ("btn", 1, True, 100, 100, False),
                ("move", 140, 100, True),
                ("move", 180, 100, True),
                ("btn", 1, False, 180, 100, False),
            ],
        )

    def test_double_tap_hold_enters_drag_immediately(self):
        h = TouchHarness()
        h.down(1, 100, 100)
        h.clock.advance(0.04)
        h.up(1, 100, 100)
        h.events.clear()

        h.clock.advance(0.15)
        h.down(2, 103, 102)
        h.clock.advance(0.03)
        h.move(2, 160, 102)
        h.up(2, 160, 102)
        self.assertEqual(
            h.events,
            [
                ("btn", 1, True, 100, 100, False),
                ("move", 160, 102, True),
                ("btn", 1, False, 160, 102, False),
            ],
        )

    def test_long_stationary_hold_fires_right_click_at_550ms(self):
        h = TouchHarness()
        h.down(1, 150, 150)
        h.clock.advance(0.54)
        self.assertEqual(h.events, [])
        h.clock.advance(0.02)
        self.assertEqual(h.events, [("click", 3, 150, 150)])
        h.up(1, 150, 150)
        self.assertEqual(h.events, [("click", 3, 150, 150)])

    def test_two_finger_tap_right_clicks_at_midpoint(self):
        h = TouchHarness()
        h.down(1, 100, 200)
        h.clock.advance(0.02)
        h.down(2, 160, 200)
        h.clock.advance(0.08)
        h.up(2, 160, 200)
        h.up(1, 100, 200)
        self.assertEqual(h.events, [("click", 3, 130.0, 200.0)])

    def test_two_finger_pinch_emits_ctrl_wheel(self):
        h = TouchHarness()
        h.down(1, 100, 200)
        h.down(2, 200, 200)
        h.clock.advance(0.02)
        h.move(1, 70, 200)
        h.move(2, 230, 200)  # spread -> zoom in (button 4 + ctrl)
        self.assertTrue(any(b == 4 and c is True for b, c in h.wheel_buttons()))
        h.move(1, 120, 200)
        h.move(2, 180, 200)  # pinch -> zoom out (button 5 + ctrl)
        self.assertTrue(any(b == 5 and c is True for b, c in h.wheel_buttons()))
        h.up(1, 120, 200)
        h.up(2, 180, 200)
        self.assertFalse(any(e[0] == "click" for e in h.events))

    def test_capture_changed_releases_drag_and_modes_mouse_off(self):
        h = TouchHarness()
        h.down(1, 50, 50)
        h.clock.advance(0.30)
        h.move(1, 90, 50)
        h.ctl.on_capture_changed(1, h.clock.now)
        self.assertEqual(h.events[-1], ("btn", 1, False, 90, 50, False))

        hm = TouchHarness(mode="mouse")
        self.assertIsNone(hm.down(1, 10, 10))
        self.assertIsNone(hm.move(1, 30, 30))
        self.assertIsNone(hm.up(1, 30, 30))
        self.assertEqual(hm.events, [])

        ho = TouchHarness(mode="off")
        self.assertEqual(ho.down(1, 10, 10), 0)
        self.assertEqual(ho.move(1, 30, 30), 0)
        self.assertEqual(ho.up(1, 30, 30), 0)
        self.assertEqual(ho.events, [])


class TestNativeTouchForwarder(unittest.TestCase):
    def _make(self, mode="scroll", dpi_scale=1.0, double_click_time=0.5, double_click_dist=16.0):
        clock = FakeClock()
        sent = []
        taps = []
        fwd = NativeTouchForwarder(
            mode=mode,
            dpi_scale=dpi_scale,
            double_click_time=double_click_time,
            double_click_dist=double_click_dist,
            send_touch=lambda op, pid, x, y, tap: sent.append((op, pid, x, y, tap)),
            on_touch_tap=lambda t: taps.append(t),
            clock=clock,
        )
        return clock, sent, taps, fwd

    def test_forwards_tap_suppressing_subslop_updates_and_snaps_end(self):
        clock, sent, taps, fwd = self._make()
        self.assertEqual(fwd.on_pointer_down(7, 100, 200, clock.now), 0)
        clock.advance(0.08)
        self.assertEqual(fwd.on_pointer_update(7, 103, 202, clock.now), 0)
        clock.advance(0.05)
        self.assertEqual(fwd.on_pointer_up(7, 104, 203, clock.now), 0)
        # Sub-slop op=2 jitter is suppressed and op=3 snaps to initial (100, 200)
        self.assertEqual(
            sent,
            [
                (1, 7, 100, 200, False),
                (3, 7, 100, 200, True),
            ],
        )
        self.assertEqual(len(taps), 1)

    def test_vertical_breakout_zeroes_horizontal_offset_first(self):
        clock, sent, taps, fwd = self._make(dpi_scale=1.0)
        fwd.on_pointer_down(1, 200, 400, clock.now)
        # Sub-slop roll (dx=6, dy=-4) suppressed
        fwd.on_pointer_update(1, 206, 396, clock.now)
        # Diagonal-vertical breakout (dx=9, dy=-12 -> |dy| >= 0.75 * |dx|)
        fwd.on_pointer_update(1, 209, 388, clock.now)
        # Subsequent update streams exact 1:1 coords
        fwd.on_pointer_update(1, 212, 360, clock.now)
        fwd.on_pointer_up(1, 212, 360, clock.now)
        self.assertEqual(
            sent,
            [
                (1, 1, 200, 400, False),
                (2, 1, 200, 388, False),
                (2, 1, 212, 360, False),
                (3, 1, 212, 360, False),
            ],
        )
        self.assertEqual(taps, [])

        # Horizontal drag streams real (x, y) immediately on breakout
        clock2, sent2, _taps2, fwd2 = self._make(dpi_scale=1.0)
        fwd2.on_pointer_down(2, 200, 400, clock2.now)
        fwd2.on_pointer_update(2, 220, 404, clock2.now)
        fwd2.on_pointer_up(2, 220, 404, clock2.now)
        self.assertEqual(
            sent2,
            [
                (1, 2, 200, 400, False),
                (2, 2, 220, 404, False),
                (3, 2, 220, 404, False),
            ],
        )

    def test_double_tap_snaps_within_window_and_unsnaps_on_drag(self):
        clock, sent, _taps, fwd = self._make(dpi_scale=1.5, double_click_time=0.5, double_click_dist=16.0)
        fwd.on_pointer_down(1, 100, 200, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_up(1, 102, 201, clock.now)
        sent.clear()

        # Second tap 20px away (< 24*1.5=36px) snaps to (100, 200)
        clock.advance(0.20)
        fwd.on_pointer_down(2, 116, 212, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_up(2, 118, 213, clock.now)
        self.assertEqual(
            sent,
            [
                (1, 2, 100, 200, False),
                (3, 2, 100, 200, True),
            ],
        )
        sent.clear()

        # Drag starting near previous tap unsnaps to real coords on lift
        clock.advance(0.15)
        fwd.on_pointer_down(3, 108, 205, clock.now)
        clock.advance(0.04)
        fwd.on_pointer_update(3, 150, 205, clock.now)
        fwd.on_pointer_up(3, 160, 205, clock.now)
        self.assertEqual(
            sent,
            [
                (1, 3, 100, 200, False),
                (2, 3, 150, 205, False),
                (3, 3, 160, 205, False),
            ],
        )

    def test_drag_and_long_press_and_multitouch_are_not_taps(self):
        # Drag past slop
        clock, sent, taps, fwd = self._make()
        fwd.on_pointer_down(1, 100, 100, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_update(1, 130, 100, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_up(1, 130, 100, clock.now)
        self.assertEqual(sent[-1], (3, 1, 130, 100, False))
        self.assertEqual(taps, [])

        # Stationary hold past 350 ms
        clock, sent, taps, fwd = self._make()
        fwd.on_pointer_down(2, 100, 100, clock.now)
        clock.advance(0.45)
        fwd.on_pointer_up(2, 100, 100, clock.now)
        self.assertEqual(sent[-1], (3, 2, 100, 100, False))
        self.assertEqual(taps, [])

        # Two simultaneous contacts suppress tap on both
        clock, sent, taps, fwd = self._make()
        fwd.on_pointer_down(1, 100, 100, clock.now)
        fwd.on_pointer_down(2, 200, 100, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_up(2, 200, 100, clock.now)
        fwd.on_pointer_up(1, 100, 100, clock.now)
        self.assertTrue(all(item[4] is False for item in sent))
        self.assertEqual(taps, [])

    def test_release_active_emits_touch_end_without_global_reset(self):
        clock, sent, _taps, fwd = self._make()
        fwd.on_pointer_down(1, 10, 20, clock.now)
        fwd.on_pointer_update(1, 30, 40, clock.now)
        fwd.on_pointer_down(2, 50, 60, clock.now)
        sent.clear()
        fwd.release_active()
        self.assertEqual(
            sent,
            [
                (3, 1, 30, 40, False),
                (3, 2, 50, 60, False),
            ],
        )
        # No global reset (op=4) and second call is a no-op
        self.assertTrue(all(item[0] != 4 for item in sent))
        sent.clear()
        fwd.release_active()
        self.assertEqual(sent, [])

    def test_capture_changed_emits_reset_and_modes_mouse_off(self):
        clock, sent, _taps, fwd = self._make()
        fwd.on_pointer_down(1, 50, 50, clock.now)
        self.assertEqual(fwd.on_capture_changed(1, clock.now), 0)
        self.assertEqual(sent[-1], (4, 0, 0.0, 0.0, False))
        # Calling reset again with no active contacts is a no-op
        fwd.reset()
        self.assertEqual(len(sent), 2)

        _c, sent_m, _t, fm = self._make(mode="mouse")
        self.assertIsNone(fm.on_pointer_down(1, 10, 10))
        self.assertIsNone(fm.on_pointer_update(1, 20, 20))
        self.assertIsNone(fm.on_pointer_up(1, 20, 20))
        self.assertEqual(sent_m, [])

        _c, sent_o, _t, fo = self._make(mode="off")
        self.assertEqual(fo.on_pointer_down(1, 10, 10), 0)
        self.assertEqual(fo.on_pointer_update(1, 20, 20), 0)
        self.assertEqual(fo.on_pointer_up(1, 20, 20), 0)
        self.assertEqual(sent_o, [])


class CapabilityAndPacketTests(unittest.TestCase):
    def test_capability_hook_records_pvm_touch_without_server_capabilities(self):
        class FakeTypeDict:
            def __init__(self, data):
                self._data = data

            def boolget(self, key, default=False):
                return bool(self._data.get(key, default))

        class FakeClient:
            def parse_server_capabilities(self, _c):
                # Xpra 6.5.5 discards c without storing self.server_capabilities
                return True

        self.assertTrue(pvm_touch.install_client_capability_hook(FakeClient))
        # Idempotent double-hook
        self.assertFalse(pvm_touch.install_client_capability_hook(FakeClient))

        c_true = FakeClient()
        self.assertTrue(c_true.parse_server_capabilities(FakeTypeDict({"pvm.touch": True})))
        self.assertFalse(hasattr(c_true, "server_capabilities"))
        self.assertTrue(pvm_touch.client_has_native_touch(c_true))

        c_false = FakeClient()
        self.assertTrue(c_false.parse_server_capabilities(FakeTypeDict({"pvm.touch": False})))
        self.assertFalse(pvm_touch.client_has_native_touch(c_false))

        c_fallback = type("OldClient", (), {"server_capabilities": FakeTypeDict({"pvm.touch": True})})()
        self.assertTrue(pvm_touch.client_has_native_touch(c_fallback))
        self.assertFalse(pvm_touch.client_has_native_touch(None))

    def test_send_touch_packet_unpacks_positional_args(self):
        received = []

        class FakePointerClient:
            def send_positional(self, packet_type, *parts):
                if not isinstance(packet_type, str):
                    raise TypeError("packet type is not a string: %s" % type(packet_type))
                received.append((packet_type, parts))

        pkt = ["pvm-touch", 1, 7, 100, 12345, 67890, 0]
        pvm_touch.send_touch_packet(FakePointerClient(), pkt)
        self.assertEqual(received, [("pvm-touch", (1, 7, 100, 12345, 67890, 0))])

    def test_is_touch_synthesized_mouse(self):
        fn = pvm_touch.is_touch_synthesized_mouse
        # MI_WP_SIGNATURE | 0x80 (PT_TOUCH) matches mouse move and button messages
        self.assertTrue(fn(pvm_touch.WM_MOUSEMOVE, 0xFF515780, 0, 10.0, 0.0))
        self.assertTrue(fn(pvm_touch.WM_LBUTTONDOWN, 0xFF515785, 0, 10.0, 0.0))
        # PT_PEN signature (0xFF515700..0xFF51577F) does not match touch signature
        self.assertFalse(fn(pvm_touch.WM_MOUSEMOVE, 0xFF515701, 0, 10.0, 0.0))
        self.assertFalse(fn(pvm_touch.WM_LBUTTONDOWN, 0xFF515701, 0, 10.0, 0.0))
        # Untagged WM_MOUSEMOVE suppressed during active touch or within 0.40s cooldown
        self.assertTrue(fn(pvm_touch.WM_MOUSEMOVE, 0, 1, 10.0, 0.0))
        self.assertTrue(fn(pvm_touch.WM_MOUSEMOVE, 0, 0, 10.2, 10.0))
        self.assertFalse(fn(pvm_touch.WM_MOUSEMOVE, 0, 0, 10.45, 10.0))
        # Untagged mouse clicks are never suppressed, even inside cooldown
        self.assertFalse(fn(pvm_touch.WM_LBUTTONDOWN, 0, 0, 10.1, 10.0))
        self.assertFalse(fn(pvm_touch.WM_RBUTTONDOWN, 0, 0, 10.1, 10.0))


class PopupZOrderAndWorkareaClampTests(unittest.TestCase):
    def test_popup_zorder_foreground_owner_demotes_topmost(self):
        # Invisible helper windows and topmost OS windows above a foreground PVM window
        chain = [
            (0x1100, False, False, False),  # invisible IME helper
            (0x1200, True, True, False),    # OS topmost overlay
        ]
        ins, demote = pvm_touch.compute_popup_insert_after(
            popup_hwnd=0x9001,
            anchor_hwnd=0x1000,
            z_above_chain=chain,
            popup_is_topmost=True,
            owner_keep_above=False,
        )
        self.assertEqual((ins, demote), (pvm_touch.HWND_NOTOPMOST, False))

        ins2, demote2 = pvm_touch.compute_popup_insert_after(
            popup_hwnd=0x9001,
            anchor_hwnd=0x1000,
            z_above_chain=chain,
            popup_is_topmost=False,
            owner_keep_above=False,
        )
        self.assertEqual((ins2, demote2), (pvm_touch.HWND_TOP, False))

    def test_popup_zorder_covered_owner_stays_below_covering_host_window(self):
        # Parent OR menu (belongs_to_owner=True) and invisible window below covering host app 0x2200
        chain = [
            (0x9000, True, False, True),    # parent OR menu of same PVM window
            (0x2100, False, False, False),  # invisible helper
            (0x2200, True, False, False),   # covering host app window (e.g. Notepad)
            (0x2300, True, False, False),   # even higher host window
        ]
        ins, demote = pvm_touch.compute_popup_insert_after(
            popup_hwnd=0x9001,
            anchor_hwnd=0x1000,
            z_above_chain=chain,
            popup_is_topmost=True,
            owner_keep_above=False,
        )
        self.assertEqual((ins, demote), (0x2200, True))

        # rewrite_popup_windowpos blocks GDK-Win32 HWND_TOPMOST (64-bit unsigned) and HWND_TOP
        new_ins, new_flags = pvm_touch.rewrite_popup_windowpos(
            0xFFFFFFFFFFFFFFFF,
            pvm_touch.SWP_NOMOVE | pvm_touch.SWP_NOSIZE,
            target_insert_after=0x2200,
            popup_is_topmost=False,
            owner_keep_above=False,
        )
        self.assertEqual(new_ins, 0x2200)
        self.assertTrue(bool(new_flags & pvm_touch.SWP_NOACTIVATE))
        self.assertTrue(bool(new_flags & pvm_touch.SWP_NOOWNERZORDER))

        new_ins_top, _ = pvm_touch.rewrite_popup_windowpos(
            pvm_touch.HWND_TOP,
            0,
            target_insert_after=0x2200,
            popup_is_topmost=False,
            owner_keep_above=False,
        )
        self.assertEqual(new_ins_top, 0x2200)

        # SWP_NOZORDER leaves hwndInsertAfter untouched while adding SWP_NOACTIVATE
        noz_ins, noz_flags = pvm_touch.rewrite_popup_windowpos(
            0,
            pvm_touch.SWP_NOZORDER,
            target_insert_after=0x2200,
            popup_is_topmost=False,
            owner_keep_above=False,
        )
        self.assertEqual(noz_ins, 0)
        self.assertTrue(bool(noz_flags & pvm_touch.SWP_NOACTIVATE))

    def test_popup_zorder_preserves_topmost_when_owner_keep_above(self):
        ins, demote = pvm_touch.compute_popup_insert_after(
            popup_hwnd=0x9001,
            anchor_hwnd=0x1000,
            z_above_chain=[(0x2200, True, False, False)],
            popup_is_topmost=True,
            owner_keep_above=True,
        )
        self.assertEqual((ins, demote), (pvm_touch.HWND_TOPMOST, False))

    def test_is_window_auto_clampable(self):
        fn = pvm_touch.is_window_auto_clampable
        self.assertTrue(fn())
        self.assertTrue(fn(size_constraints={"minimum-size": (400, 300), "maximum-size": (4096, 4096)}))
        self.assertFalse(fn(is_or=True))
        self.assertFalse(fn(is_tray=True))
        self.assertFalse(fn(fullscreen=True))
        self.assertFalse(fn(maximized=True))
        self.assertFalse(fn(iconified=True))
        self.assertFalse(fn(gtk_resizable=False))
        self.assertFalse(fn(metadata={"resizable": False}))
        self.assertFalse(fn(size_constraints={"resizable": False}))
        self.assertFalse(fn(size_constraints={"minimum-size": (500, 360), "maximum-size": (500, 360)}))

    def test_clamp_window_geometry_to_workarea(self):
        clamp = pvm_touch.clamp_window_geometry_to_workarea
        # Fits completely inside workarea -> untouched
        pos, sz, sz_chg, pos_chg = clamp(
            pos=(100, 80),
            client_size=(900, 650),
            workarea=(0, 0, 1920, 1128),
            frame_extents=(1, 45, 1, 1),
            min_client_size=(400, 300),
            scale=1,
        )
        self.assertEqual((pos, sz, sz_chg, pos_chg), ((100, 80), (900, 650), False, False))

        # Oversized on both axes -> shrinks to workarea minus visible chrome and pulls into workarea
        pos2, sz2, sz_chg2, pos_chg2 = clamp(
            pos=(200, 120),
            client_size=(2200, 1400),
            workarea=(0, 0, 1920, 1128),
            frame_extents=(1, 45, 1, 1),
            min_client_size=(400, 300),
            scale=1,
        )
        self.assertEqual(sz2, (1918, 1082))
        self.assertEqual(pos2, (0, 0))
        self.assertTrue(sz_chg2)
        self.assertTrue(pos_chg2)

        # Respects minimum-size floor and top-left titlebar priority
        pos3, sz3, sz_chg3, _ = clamp(
            pos=(-40, -20),
            client_size=(1400, 900),
            workarea=(0, 0, 800, 1200),
            frame_extents=(1, 40, 1, 1),
            min_client_size=(860, 300),
            scale=1,
        )
        self.assertEqual(sz3, (860, 900))
        self.assertEqual(pos3[0], 0)
        self.assertEqual(pos3[1], 0)
        self.assertTrue(sz_chg3)

        # GDK scale=2 conversion
        pos4, sz4, sz_chg4, _ = clamp(
            pos=(50, 40),
            client_size=(1400, 900),
            workarea=(0, 0, 1920, 1128),
            frame_extents=(2, 46, 2, 2),
            min_client_size=(300, 200),
            scale=2,
        )
        self.assertEqual(sz4, (958, 540))
        self.assertEqual(pos4, (0, 0))
        self.assertTrue(sz_chg4)


class CornerNcHitTestTests(unittest.TestCase):
    def test_outer_border_widens_bottom_corners(self):
        fn = pvm_touch.remap_corner_nchittest
        ext = (100, 80, 1700, 1128)
        cli = (108, 125, 1692, 1120)
        # 150% DPI -> border_span = 48px
        self.assertEqual(fn(pvm_touch.HTRIGHT, 1695, 1100, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTBOTTOMRIGHT)
        self.assertEqual(fn(pvm_touch.HTBOTTOM, 1665, 1124, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTBOTTOMRIGHT)
        self.assertEqual(fn(pvm_touch.HTLEFT, 104, 1100, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTBOTTOMLEFT)
        self.assertEqual(fn(pvm_touch.HTBOTTOM, 130, 1124, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTBOTTOMLEFT)
        # Higher along right edge stays single-axis HTRIGHT
        self.assertEqual(fn(pvm_touch.HTRIGHT, 1695, 900, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTRIGHT)

    def test_inner_client_triangle_only_in_touch_context(self):
        fn = pvm_touch.remap_corner_nchittest
        ext = (100, 80, 1700, 1128)
        cli = (108, 125, 1692, 1120)
        # At 150% DPI: grip = 30px, diag = 39px
        # Near bottom-right inside client area: dx=10, dy=10 (sum=20 <= 39)
        self.assertEqual(fn(pvm_touch.HTCLIENT, 1682, 1110, ext, cli, dpi_scale=1.5, is_touch_context=True), pvm_touch.HTBOTTOMRIGHT)
        self.assertEqual(fn(pvm_touch.HTCLIENT, 1682, 1110, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTCLIENT)
        # Near bottom-left inside client area: dx=8, dy=12 (sum=20 <= 39)
        self.assertEqual(fn(pvm_touch.HTCLIENT, 116, 1108, ext, cli, dpi_scale=1.5, is_touch_context=True), pvm_touch.HTBOTTOMLEFT)
        # Outside triangle stays HTCLIENT even in touch context
        self.assertEqual(fn(pvm_touch.HTCLIENT, 1665, 1095, ext, cli, dpi_scale=1.5, is_touch_context=True), pvm_touch.HTCLIENT)
        self.assertEqual(fn(pvm_touch.HTCLIENT, 900, 600, ext, cli, dpi_scale=1.5, is_touch_context=True), pvm_touch.HTCLIENT)

    def test_slate_mode_cache_and_nchittest_fast_path(self):
        clock = FakeClock()
        calls = [0]
        values = [1]

        def getter():
            calls[0] += 1
            return values[0]

        cache = pvm_touch.SlateModeCache(getter, ttl_s=1.0, clock=clock)
        self.assertFalse(cache.is_slate_mode())
        self.assertEqual(calls[0], 1)

        # Within 1.0s TTL, cached value is reused without invoking getter again
        values[0] = 0
        clock.advance(0.9)
        self.assertFalse(cache.is_slate_mode())
        self.assertEqual(calls[0], 1)

        # After 1.0s TTL expires, getter is queried again and slate mode updates
        clock.advance(0.2)
        self.assertTrue(cache.is_slate_mode())
        self.assertEqual(calls[0], 2)

        # Fast-path filter skips non-touch HTCLIENT, keeps touch HTCLIENT and outer borders
        fast = pvm_touch.should_check_nchittest_corners
        self.assertFalse(fast(pvm_touch.HTCLIENT, False))
        self.assertTrue(fast(pvm_touch.HTCLIENT, True))
        self.assertTrue(fast(pvm_touch.HTLEFT, False))
        self.assertTrue(fast(pvm_touch.HTRIGHT, False))
        self.assertTrue(fast(pvm_touch.HTBOTTOM, False))
        self.assertFalse(fast(pvm_touch.HTCAPTION, True))


class CursorClassificationTests(unittest.TestCase):
    @staticmethod
    def _cd(name=None, w=24, h=24, xhot=2, yhot=2, pixels=b"\x01", serial=10):
        base = ("png", 0, 0, w, h, xhot, yhot, serial, pixels)
        if name is None:
            return base
        return base + (name,)

    def test_extract_cursor_name(self):
        fn = pvm_touch.extract_cursor_name
        self.assertEqual(fn(self._cd("Left_Ptr")), "left_ptr")
        self.assertEqual(fn(self._cd(b"  Progress \n")), "progress")
        self.assertEqual(fn(self._cd(bytearray(b"XTerm"))), "xterm")
        self.assertEqual(fn(self._cd(None)), "")
        self.assertEqual(fn(()), "")
        self.assertEqual(fn(None), "")
        self.assertEqual(fn(self._cd(12345)), "")

    def test_is_explicit_progress_cursor(self):
        fn = pvm_touch.is_explicit_progress_cursor
        self.assertTrue(fn(self._cd("progress")))
        self.assertTrue(fn(self._cd(b"left_ptr_watch")))
        self.assertTrue(fn(self._cd(" Progress ")))
        self.assertFalse(fn(self._cd("left_ptr")))
        self.assertFalse(fn(self._cd("wait")))
        self.assertFalse(fn(self._cd(None)))
        self.assertFalse(fn(None))

    def test_is_busy_replaceable_named_cursors(self):
        fn = pvm_touch.is_busy_replaceable_cursor
        self.assertTrue(fn(None))
        self.assertTrue(fn(()))
        for name in ("default", "left_ptr", "arrow", "top_left_arrow", "progress", "left_ptr_watch"):
            self.assertTrue(fn(self._cd(name)), msg=name)
        for name in (
            "hand2",
            "hand1",
            "pointer",
            "pointing_hand",
            "xterm",
            "text",
            "ibeam",
            "grab",
            "grabbing",
            "wait",
            "watch",
            "crosshair",
            "sb_h_double_arrow",
            "sb_v_double_arrow",
            "nwse-resize",
            "col-resize",
        ):
            self.assertFalse(fn(self._cd(name)), msg=name)

    def test_is_busy_replaceable_unnamed_default_match_and_mismatch(self):
        fn = pvm_touch.is_busy_replaceable_cursor
        default_cd = self._cd("", w=24, h=24, xhot=12, yhot=12, pixels=b"arrow_px", serial=42)
        # Matching pixels (index 8 in 10-tuple)
        self.assertTrue(fn(self._cd("", w=24, h=24, xhot=12, yhot=12, pixels=b"arrow_px", serial=99), default_cd))
        # Matching serial (index 7 in 10-tuple)
        self.assertTrue(fn(self._cd("", w=24, h=24, xhot=12, yhot=12, pixels=b"other_px", serial=42), default_cd))
        # Server 9-tuple default_cursor_data: [6]=serial, [7]=pixels, [8]=name
        server_default_cd = (0, 0, 24, 24, 12, 12, 42, b"srv_arrow_px", "")
        self.assertTrue(fn(self._cd("", w=24, h=24, xhot=12, yhot=12, pixels=b"srv_arrow_px", serial=99), server_default_cd))
        self.assertTrue(fn(self._cd("", w=24, h=24, xhot=12, yhot=12, pixels=b"other_px", serial=42), server_default_cd))
        # Legacy _process_cursor 12-tuple default_cursor_data: [7]=serial, [8]=pixels
        legacy_default_cd = ("raw", 0, 0, 24, 24, 12, 12, 77, b"legacy_px", "", 24, (-1, -1))
        self.assertTrue(fn(self._cd("", w=24, h=24, xhot=12, yhot=12, pixels=b"legacy_px", serial=99), legacy_default_cd))
        self.assertTrue(fn(self._cd("", w=24, h=24, xhot=12, yhot=12, pixels=b"other_px", serial=77), legacy_default_cd))
        # Mismatch falls through to hotspot heuristic: arrow hotspot returns True, centered/other returns False
        self.assertTrue(fn(self._cd("", w=48, h=48, xhot=4, yhot=4, pixels=b"claude_arrow", serial=99), server_default_cd))
        self.assertFalse(fn(self._cd("", w=24, h=24, xhot=12, yhot=12, pixels=b"custom_px", serial=99), server_default_cd))

    def test_is_busy_replaceable_unnamed_hotspot_heuristic(self):
        fn = pvm_touch.is_busy_replaceable_cursor
        # Top-left arrow hotspot
        self.assertTrue(fn(self._cd("", w=24, h=24, xhot=0, yhot=0)))
        self.assertTrue(fn(self._cd("", w=24, h=24, xhot=4, yhot=4)))
        # 48x48 Adwaita unnamed arrow (150% DPI) and link hand
        self.assertTrue(fn(self._cd("", w=48, h=48, xhot=14, yhot=8)))
        self.assertFalse(fn(self._cd("", w=48, h=48, xhot=20, yhot=6)))
        # X11 initial root default cursor (serial=1, 16x16, center hotspot 7,7)
        self.assertTrue(fn(self._cd("", w=16, h=16, xhot=7, yhot=7, serial=1)))
        self.assertFalse(fn(self._cd("", w=16, h=16, xhot=7, yhot=7, serial=5)))
        # Centered hotspot (crosshair/ibeam/wait) and 24x24 hand hotspot
        self.assertFalse(fn(self._cd("", w=24, h=24, xhot=12, yhot=12)))
        self.assertFalse(fn(self._cd("", w=24, h=24, xhot=10, yhot=4)))
        # Invalid zero dimensions
        self.assertFalse(fn(self._cd("", w=0, h=24, xhot=0, yhot=0)))
        # Too short to inspect hotspot -> fallback True
        self.assertTrue(fn(("png", 0, 0)))


class AniCursorAndEnvTests(unittest.TestCase):
    def test_normalize_cursor_frame_identity_pad_and_downscale(self):
        norm = pvm_touch.normalize_cursor_frame
        px2x2 = bytes([
            255, 0, 0, 255,  0, 255, 0, 255,
            0, 0, 255, 255,  0, 0, 0, 0,
        ])
        out, w, h, xh, yh = norm(px2x2, 2, 2, 1, 0, 2, 2)
        self.assertEqual((out, w, h, xh, yh), (px2x2, 2, 2, 1, 0))

        # Pad smaller frame at (0, 0) preserving hotspot
        out_p, wp, hp, xhp, yhp = norm(px2x2, 2, 2, 1, 0, 4, 4)
        self.assertEqual((wp, hp, xhp, yhp), (4, 4, 1, 0))
        self.assertEqual(len(out_p), 4 * 4 * 4)
        self.assertEqual(list(out_p[0:4]), [255, 0, 0, 255])
        self.assertEqual(list(out_p[8:12]), [0, 0, 0, 0])

        # Downscale 72x72 hot=(9,3) -> 64x64 hot=(8,3)
        solid = bytes([10, 20, 30, 255]) * (72 * 72)
        out_d, wd, hd, xhd, yhd = norm(solid, 72, 72, 9, 3, 64, 64)
        self.assertEqual((wd, hd, xhd, yhd), (64, 64, 8, 3))
        self.assertEqual(len(out_d), 64 * 64 * 4)
        self.assertEqual(list(out_d[0:4]), [10, 20, 30, 255])

    def test_build_cur_bytes_bottom_up_bgra_and_positive_double_height(self):
        import struct

        # 2x2: row0 = [red opaque, transparent], row1 = [blue opaque, green semi]
        rgba = bytes([
            255, 0, 0, 255,   0, 0, 0, 0,
            0, 0, 255, 255,   0, 255, 0, 128,
        ])
        cur = pvm_touch.build_cur_bytes(rgba, 2, 2, 1, 0)
        reserved, ctype, count = struct.unpack_from("<HHH", cur, 0)
        self.assertEqual((reserved, ctype, count), (0, 2, 1))
        bw, bh, _cc, _res, hx, hy, dib_sz, offset = struct.unpack_from("<BBBBHHII", cur, 6)
        self.assertEqual((bw, bh, hx, hy, offset), (2, 2, 1, 0, 22))
        bi_size, bi_w, bi_h, planes, bpp, comp, img_sz = struct.unpack_from("<IiiHHII", cur, 22)
        self.assertEqual((bi_size, bi_w, bi_h, planes, bpp, comp), (40, 2, 4, 1, 32, 0))
        self.assertEqual(dib_sz, 40 + img_sz)
        # First XOR row must be source row1 (bottom-up): blue opaque then green semi in BGRA
        xor_off = 22 + 40
        self.assertEqual(list(cur[xor_off : xor_off + 8]), [255, 0, 0, 255, 0, 255, 0, 128])
        # Second XOR row must be source row0: red opaque then transparent
        self.assertEqual(list(cur[xor_off + 8 : xor_off + 16]), [0, 0, 255, 255, 0, 0, 0, 0])
        # AND mask (stride 4 bytes/row): bottom row has both opaque (0x00), top row has col1 transparent (0x40)
        and_off = xor_off + 16
        self.assertEqual(cur[and_off], 0x00)
        self.assertEqual(cur[and_off + 4], 0x40)

    def test_build_ani_bytes_riff_acon_and_rate_jiffies(self):
        import struct

        frame = bytes([10, 20, 30, 255]) * 4
        ani = pvm_touch.build_ani_bytes([frame, frame], 2, 2, 0, 0, [16, 50])
        self.assertEqual(ani[0:4], b"RIFF")
        riff_sz = struct.unpack_from("<I", ani, 4)[0]
        self.assertEqual(riff_sz + 8, len(ani))
        self.assertEqual(ani[8:12], b"ACON")
        self.assertEqual(ani[12:16], b"anih")
        anih = struct.unpack_from("<9I", ani, 20)
        self.assertEqual(anih[0], 36)
        self.assertEqual(anih[1], 2)
        self.assertEqual(anih[2], 2)
        self.assertEqual(anih[8], 1)  # AF_ICON
        self.assertEqual(ani[56:60], b"rate")
        jiffies = struct.unpack_from("<2I", ani, 64)
        self.assertEqual(jiffies, (1, 3))
        self.assertEqual(ani[72:76], b"LIST")
        self.assertEqual(ani[80:84], b"fram")
        self.assertEqual(ani[84:88], b"icon")

    def test_build_env_block_and_titlebar_hit_tests(self):
        block = pvm_touch.build_env_block({"A": "1", "DROP": "x"}, {"DROP": None, "PVM_CURSOR_FEEDBACK": "99,ev"})
        self.assertTrue(block.endswith("\x00\x00"))
        entries = [e for e in block.split("\x00") if e]
        self.assertIn("A=1", entries)
        self.assertIn("PVM_CURSOR_FEEDBACK=99,ev", entries)
        self.assertFalse(any(e.startswith("DROP=") for e in entries))

        for ht in (pvm_touch.HTCAPTION, pvm_touch.HTSYSMENU, pvm_touch.HTMENU, pvm_touch.HTMINBUTTON, pvm_touch.HTMAXBUTTON, pvm_touch.HTCLOSE):
            self.assertIn(ht, pvm_touch._TITLEBAR_HT)
        for ht in range(10, 18):
            self.assertNotIn(ht, pvm_touch._TITLEBAR_HT)

    def test_progress_cursor_packet_rebuilds_on_pixel_change_same_size(self):
        import sys
        import zlib

        if sys.platform != "win32":
            self.skipTest("win32-only CreateIconFromResourceEx path")
        pvm_touch._destroy_xfce_progress_cursor()
        try:
            frame_a = bytes([255, 0, 0, 255]) * (16 * 16)
            frame_b = bytes([0, 0, 255, 255]) * (16 * 16)
            pvm_touch._on_progress_cursor_packet(None, ("pvm-progress-cursor", 16, 16, 1, 1, [16], zlib.compress(frame_a)))
            key_a = pvm_touch._xfce_progress_cursor_key
            cur_a = pvm_touch._xfce_progress_cursor
            self.assertTrue(cur_a)
            # Same payload should keep the exact same handle.
            pvm_touch._on_progress_cursor_packet(None, ("pvm-progress-cursor", 16, 16, 1, 1, [16], zlib.compress(frame_a)))
            self.assertEqual(pvm_touch._xfce_progress_cursor, cur_a)
            # Different pixels with identical dimensions/delays must produce a new cache key.
            pvm_touch._on_progress_cursor_packet(None, ("pvm-progress-cursor", 16, 16, 1, 1, [16], zlib.compress(frame_b)))
            self.assertNotEqual(pvm_touch._xfce_progress_cursor_key, key_a)
            self.assertTrue(pvm_touch._xfce_progress_cursor)
        finally:
            pvm_touch._destroy_xfce_progress_cursor()

    def test_compute_pass_input_exstyle_ulw_rgba_vs_opaque(self):
        fn = pvm_touch.compute_pass_input_exstyle
        layered = pvm_touch.WS_EX_LAYERED
        trans = pvm_touch.WS_EX_TRANSPARENT
        noact = pvm_touch.WS_EX_NOACTIVATE

        # RGBA / UpdateLayeredWindow popup (has-alpha=True): must never request LWA_ALPHA
        new_ex, need_lwa, applied = fn(0, True, True, False, False)
        self.assertEqual(new_ex, layered | trans | noact)
        self.assertFalse(need_lwa)
        self.assertTrue(applied)

        # Clearing pass-input on a ULW window clears WS_EX_TRANSPARENT but keeps WS_EX_LAYERED
        cleared_ex, need_lwa2, applied2 = fn(new_ex, False, True, False, True)
        self.assertEqual(cleared_ex, layered | noact)
        self.assertFalse(need_lwa2)
        self.assertFalse(applied2)

        # Opaque window without prior WS_EX_LAYERED: requests LWA_ALPHA, then removes WS_EX_LAYERED on clear
        op_ex, op_lwa, op_applied = fn(0, True, False, False, False)
        self.assertEqual(op_ex, layered | trans | noact)
        self.assertTrue(op_lwa)
        self.assertTrue(op_applied)

        op_cleared, op_lwa2, op_applied2 = fn(op_ex, False, False, False, True)
        self.assertEqual(op_cleared, noact)
        self.assertFalse(op_lwa2)
        self.assertFalse(op_applied2)

        # Clearing when never applied is a no-op
        noop_ex, noop_lwa, noop_applied = fn(layered, False, False, True, False)
        self.assertEqual((noop_ex, noop_lwa, noop_applied), (layered, False, False))

    def test_client_busy_hooks_on_subsystem_get_caps_and_handlers(self):
        import sys

        if sys.platform != "win32":
            self.skipTest("win32-only client busy hook registration")

        class FakePointerClient:
            def __init__(self):
                self.handlers = []

            def get_caps(self):
                return {"pointer": True}

            def init_authenticated_packet_handlers(self):
                pass

            def add_packet_handler(self, pkt_type, cb, main_thread=False):
                self.handlers.append((pkt_type, cb, main_thread))

            def cleanup(self):
                pass

        self.assertTrue(pvm_touch._install_client_busy_hooks(FakePointerClient))
        # Idempotent
        self.assertFalse(pvm_touch._install_client_busy_hooks(FakePointerClient))

        inst = FakePointerClient()
        caps = inst.get_caps()
        self.assertIs(caps.get("pvm.busy"), True)
        self.assertIs(caps.get("pointer"), True)

        inst.init_authenticated_packet_handlers()
        inst.init_authenticated_packet_handlers()
        pkt_types = [h[0] for h in inst.handlers]
        self.assertEqual(pkt_types, ["pvm-busy", "pvm-progress-cursor"])
        self.assertTrue(all(h[2] is True for h in inst.handlers))


if __name__ == "__main__":
    unittest.main()
