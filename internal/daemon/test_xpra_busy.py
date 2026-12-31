import ast
import os
import tempfile
import unittest
from time import monotonic


def _load_startup_helpers():
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "xpra_start.py")
    with open(path, "r", encoding="utf-8") as f:
        source = f.read()
    tree = ast.parse(source, filename=path)
    want = {
        "_parse_startup_message",
        "_StartupMessageAssembler",
        "_StartupTracker",
        "_extract_cursor_size",
        "_unpremultiply_bgra_to_rgba",
        "_resolve_cursor_theme",
    }
    body = [
        node for node in tree.body
        if isinstance(node, (ast.FunctionDef, ast.ClassDef)) and node.name in want
    ]
    mod = ast.Module(body=body, type_ignores=[])
    ns = {"monotonic": monotonic, "os": os}
    exec(compile(mod, path, "exec"), ns)
    return (
        ns["_parse_startup_message"],
        ns["_StartupMessageAssembler"],
        ns["_StartupTracker"],
        ns["_extract_cursor_size"],
        ns["_unpremultiply_bgra_to_rgba"],
        ns["_resolve_cursor_theme"],
    )


(
    _parse_startup_message,
    _StartupMessageAssembler,
    _StartupTracker,
    _extract_cursor_size,
    _unpremultiply_bgra_to_rgba,
    _resolve_cursor_theme,
) = _load_startup_helpers()


class FakeClock:
    def __init__(self):
        self.t = 100.0
        self._next_id = 1
        self._timers = {}

    def now(self):
        return self.t

    def schedule(self, delay_s, cb):
        tok = self._next_id
        self._next_id += 1
        self._timers[tok] = (self.t + delay_s, cb)
        return tok

    def cancel(self, tok):
        self._timers.pop(tok, None)

    def advance(self, dt):
        target = self.t + dt
        while True:
            due = [
                (when, tok, cb)
                for tok, (when, cb) in self._timers.items()
                if when <= target + 1e-9
            ]
            if not due:
                break
            due.sort(key=lambda item: (item[0], item[1]))
            when, tok, cb = due[0]
            self._timers.pop(tok, None)
            self.t = when
            cb()
        self.t = target


class ParseStartupMessageTests(unittest.TestCase):
    def test_basic_actions(self):
        self.assertEqual(_parse_startup_message('new: ID="pvm-123" NAME=Firefox'), ("new", "pvm-123"))
        self.assertEqual(_parse_startup_message("change: ID=abc-1 WORKSPACE=0"), ("change", "abc-1"))
        self.assertEqual(_parse_startup_message("remove: ID=xyz-9\x00"), ("remove", "xyz-9"))

    def test_escapes_and_quotes(self):
        self.assertEqual(_parse_startup_message(r'new: ID="a\"b\\c"'), ("new", 'a"b\\c'))
        self.assertEqual(_parse_startup_message(r"new: ID=foo\ bar NAME=X"), ("new", "foo bar"))

    def test_invalid(self):
        self.assertIsNone(_parse_startup_message(""))
        self.assertIsNone(_parse_startup_message("bogus: ID=123"))
        self.assertIsNone(_parse_startup_message("new: NAME=only"))
        self.assertIsNone(_parse_startup_message('new: ID=""'))


class StartupMessageAssemblerTests(unittest.TestCase):
    def test_reassembles_chunks_per_sender(self):
        asm = _StartupMessageAssembler()
        msg1 = b'new: ID="sender-one-12345" NAME=App\x00'
        msg2 = b'remove: ID="sender-two-67890"\x00'
        self.assertIsNone(asm.feed(1, msg1[:20], begin=True))
        self.assertIsNone(asm.feed(2, msg2[:20], begin=True))
        self.assertEqual(asm.feed(1, msg1[20:], begin=False), ("new", "sender-one-12345"))
        self.assertEqual(asm.feed(2, msg2[20:], begin=False), ("remove", "sender-two-67890"))

    def test_ignores_orphan_continuation(self):
        asm = _StartupMessageAssembler()
        self.assertIsNone(asm.feed(42, b"remove: ID=orphan\x00", begin=False))

    def test_accepts_byte_list(self):
        asm = _StartupMessageAssembler()
        raw = b"new: ID=list-1\x00"
        self.assertEqual(asm.feed(7, list(raw), begin=True), ("new", "list-1"))


class StartupTrackerTests(unittest.TestCase):
    def _make(self):
        clock = FakeClock()
        events = []
        tracker = _StartupTracker(
            now_fn=clock.now,
            schedule_fn=clock.schedule,
            cancel_fn=clock.cancel,
            on_busy_changed=events.append,
        )
        return clock, events, tracker

    def test_min_show_duration(self):
        clock, events, tracker = self._make()
        tracker.start("s1")
        self.assertTrue(tracker.busy)
        self.assertEqual(events, [True])
        clock.advance(0.05)
        tracker.remove("s1")
        self.assertTrue(tracker.busy)
        clock.advance(0.19)
        self.assertTrue(tracker.busy)
        clock.advance(0.02)
        self.assertFalse(tracker.busy)
        self.assertEqual(events, [True, False])

    def test_max_timeout(self):
        clock, events, tracker = self._make()
        tracker.start("stuck")
        clock.advance(7.9)
        self.assertTrue(tracker.busy)
        clock.advance(0.2)
        self.assertFalse(tracker.busy)
        self.assertEqual(events, [True, False])

    def test_ignores_or_and_tray_windows(self):
        clock, events, tracker = self._make()
        tracker.start("s1")
        clock.advance(0.3)
        tracker.on_window_mapped(10, startup_id="s1", is_or=True)
        tracker.on_window_mapped(11, startup_id="s1", is_tray=True)
        tracker.on_window_activated(12, is_or=True)
        tracker.on_window_title_changed(13, is_tray=True)
        self.assertTrue(tracker.busy)
        tracker.on_window_mapped(14, startup_id="s1", is_or=False, is_tray=False)
        self.assertFalse(tracker.busy)
        self.assertEqual(events, [True, False])

    def test_any_normal_window_map_clears_pending(self):
        clock, events, tracker = self._make()
        tracker.start("s1")
        clock.advance(0.3)
        tracker.on_window_mapped(20, startup_id="other")
        self.assertFalse(tracker.busy)
        self.assertEqual(events, [True, False])

    def test_synthetic_superseded_by_non_synthetic_new(self):
        clock, events, tracker = self._make()
        tracker.start("pvm-1-100", origin_wid=10, synthetic=True)
        clock.advance(0.3)
        tracker.start("x11-real-200", origin_wid=10, synthetic=False)
        clock.advance(0.2)
        tracker.remove("x11-real-200", from_x11=True)
        self.assertFalse(tracker.busy)
        self.assertEqual(events, [True, False])

    def test_x11_remove_clears_older_synthetic_entries(self):
        clock, events, tracker = self._make()
        tracker.start("pvm-1-100", origin_wid=10, synthetic=True)
        clock.advance(0.05)
        tracker.start("x11-real-200", origin_wid=10, synthetic=False)
        # Simulate a late-arriving synthetic entry that arrived after X11 new:
        tracker.start("pvm-2-101", origin_wid=10, synthetic=True)
        # Wait past min show, then X11 remove clears only older synthetic entries
        clock.advance(0.3)
        tracker.remove("x11-real-200", from_x11=True)
        self.assertFalse(tracker.busy)

    def test_empty_startup_id_clears_pending(self):
        clock, events, tracker = self._make()
        tracker.start("s1")
        clock.advance(0.3)
        tracker.on_window_mapped(22, startup_id="")
        self.assertFalse(tracker.busy)

    def test_origin_activate_grace(self):
        clock, events, tracker = self._make()
        tracker.start("s1", origin_wid=100)
        clock.advance(0.3)
        tracker.on_window_activated(100)
        self.assertTrue(tracker.busy)
        clock.advance(0.2)
        tracker.on_window_activated(100)
        self.assertFalse(tracker.busy)

    def test_non_origin_activate_clears_immediately(self):
        clock, events, tracker = self._make()
        tracker.start("s1", origin_wid=100)
        clock.advance(0.3)
        tracker.on_window_activated(200)
        self.assertFalse(tracker.busy)

    def test_title_change_skips_origin_and_respects_min_age(self):
        clock, events, tracker = self._make()
        tracker.start("s1", origin_wid=100)
        clock.advance(0.05)
        tracker.on_window_title_changed(300)
        self.assertTrue(tracker.busy)
        clock.advance(0.3)
        # Title update on origin window (e.g. Claude streaming title) must not cancel busy
        tracker.on_window_title_changed(100)
        self.assertTrue(tracker.busy)
        # Title update on a non-origin window clears busy
        tracker.on_window_title_changed(300)
        self.assertFalse(tracker.busy)


class ProgressCursorHelperTests(unittest.TestCase):
    def test_extract_cursor_size(self):
        self.assertEqual(_extract_cursor_size(((48, 48), (32767, 32767))), 48)
        self.assertEqual(_extract_cursor_size((64, 64)), 64)
        self.assertEqual(_extract_cursor_size([32]), 32)
        self.assertEqual(_extract_cursor_size(36), 36)
        self.assertEqual(_extract_cursor_size(()), 24)
        self.assertEqual(_extract_cursor_size(None, fallback=32), 32)
        self.assertEqual(_extract_cursor_size((("bad",),), fallback=28), 28)
        self.assertEqual(_extract_cursor_size(False, fallback=24), 24)

    def test_unpremultiply_bgra_to_rgba(self):
        raw = bytes([
            # transparent (non-zero rgb ignored)
            10, 20, 30, 0,
            # opaque BGRA -> RGBA swap
            10, 20, 30, 255,
            # semi-transparent premultiplied (b=32, g=64, r=128, a=128)
            32, 64, 128, 128,
            # overflowing premultiplied r=200 > a=100 clamped to 255
            0, 0, 200, 100,
        ])
        out = _unpremultiply_bgra_to_rgba(raw)
        self.assertEqual(list(out[0:4]), [0, 0, 0, 0])
        self.assertEqual(list(out[4:8]), [30, 20, 10, 255])
        self.assertEqual(list(out[8:12]), [255, 128, 64, 128])
        self.assertEqual(list(out[12:16]), [255, 0, 0, 100])

    def test_resolve_cursor_theme_precedence(self):
        with tempfile.TemporaryDirectory() as home:
            gdir = os.path.join(home, ".config", "gtk-3.0")
            os.makedirs(gdir, exist_ok=True)
            with open(os.path.join(gdir, "settings.ini"), "w", encoding="utf-8") as f:
                f.write("[Settings]\ngtk-cursor-theme-name=Breeze\n")

            self.assertEqual(
                _resolve_cursor_theme(home_dir=home, resource_manager="", env={}),
                "Breeze",
            )
            self.assertEqual(
                _resolve_cursor_theme(home_dir=home, resource_manager="", env={"XCURSOR_THEME": "DMZ-White"}),
                "DMZ-White",
            )
            self.assertEqual(
                _resolve_cursor_theme(
                    home_dir=home,
                    resource_manager="Xft.dpi:\t144\nXcursor.theme:\tAdwaita\n",
                    env={"XCURSOR_THEME": "DMZ-White"},
                ),
                "Adwaita",
            )
        with tempfile.TemporaryDirectory() as empty_home:
            self.assertIsNone(_resolve_cursor_theme(home_dir=empty_home, resource_manager="", env={}))

    def test_after_import_hooks_include_core_shape_before_window(self):
        src_path = os.path.join(os.path.dirname(__file__), "xpra_start.py")
        with open(src_path, "r", encoding="utf-8") as f:
            src = f.read()
        self.assertIn('"xpra.x11.models.core": _patch_core_shape', src)
        core_idx = src.index('"xpra.x11.models.core": _patch_core_shape')
        win_idx = src.index('"xpra.x11.models.window":')
        self.assertLess(core_idx, win_idx)
        self.assertIn("def _patch_core_shape(", src)
        self.assertIn("init_xshape_events()", src)
        self.assertIn("window.show()", src)


if __name__ == "__main__":
    unittest.main()
