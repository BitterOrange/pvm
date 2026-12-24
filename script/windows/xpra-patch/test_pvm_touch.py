import unittest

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
    def _make(self, mode="scroll", dpi_scale=1.0):
        clock = FakeClock()
        sent = []
        taps = []
        fwd = NativeTouchForwarder(
            mode=mode,
            dpi_scale=dpi_scale,
            send_touch=lambda op, pid, x, y, tap: sent.append((op, pid, x, y, tap)),
            on_touch_tap=lambda t: taps.append(t),
            clock=clock,
        )
        return clock, sent, taps, fwd

    def test_forwards_begin_update_end_realtime_and_marks_tap(self):
        clock, sent, taps, fwd = self._make()
        self.assertEqual(fwd.on_pointer_down(7, 100, 200, clock.now), 0)
        clock.advance(0.08)
        self.assertEqual(fwd.on_pointer_update(7, 103, 202, clock.now), 0)
        clock.advance(0.05)
        self.assertEqual(fwd.on_pointer_up(7, 104, 203, clock.now), 0)
        self.assertEqual(
            sent,
            [
                (1, 7, 100, 200, False),
                (2, 7, 103, 202, False),
                (3, 7, 104, 203, True),
            ],
        )
        self.assertEqual(len(taps), 1)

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


if __name__ == "__main__":
    unittest.main()
