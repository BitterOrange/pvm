import ast
import os
import sys
import threading
import time
import unittest
from collections import deque
from concurrent.futures import ThreadPoolExecutor
from time import monotonic


def _load_fps_helpers():
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "xpra_start.py")
    with open(path, "r", encoding="utf-8") as f:
        source = f.read()
    tree = ast.parse(source, filename=path)
    want_names = {
        "_SMALL_LOSSLESS_PIXELS",
        "_LOSSLESS_PIXELS",
        "_QUIET_LOSSLESS_PIXELS",
        "_QUIET_SECONDS",
        "_PRESERVED_AUTO_ENCODINGS",
        "_MAX_UNFOCUSED_BATCH_DELAY_MS",
        "_MAX_BATCH_CAP_QUEUE_SIZE",
        "_PerWindowSerialExecutor",
        "_cap_batch_delay",
        "_normalize_video_pixel_format",
        "_pvm_select_auto_encoding",
        "_wrap_window_source_instance",
    }
    body = []
    for node in tree.body:
        if isinstance(node, (ast.FunctionDef, ast.ClassDef)) and node.name in want_names:
            body.append(node)
        elif isinstance(node, ast.Assign):
            targets = [t.id for t in node.targets if isinstance(t, ast.Name)]
            if any(name in want_names for name in targets):
                body.append(node)
    mod = ast.Module(body=body, type_ignores=[])
    ns = {
        "os": os,
        "sys": sys,
        "threading": threading,
        "deque": deque,
        "ThreadPoolExecutor": ThreadPoolExecutor,
        "monotonic": monotonic,
    }
    exec(compile(mod, path, "exec"), ns)
    return source, ns


def _load_install_sharp_policy():
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "xpra_start.py")
    with open(path, "r", encoding="utf-8") as f:
        source = f.read()
    tree = ast.parse(source, filename=path)
    body = [
        node for node in tree.body
        if isinstance(node, ast.FunctionDef) and node.name == "_install_sharp_encoding_policy"
    ]
    mod = ast.Module(body=body, type_ignores=[])
    ns = dict(_NS)
    ns["monotonic"] = monotonic
    exec(compile(mod, path, "exec"), ns)
    return ns["_install_sharp_encoding_policy"]


_SOURCE, _NS = _load_fps_helpers()
_SMALL_LOSSLESS_PIXELS = _NS["_SMALL_LOSSLESS_PIXELS"]
_QUIET_LOSSLESS_PIXELS = _NS["_QUIET_LOSSLESS_PIXELS"]
_PerWindowSerialExecutor = _NS["_PerWindowSerialExecutor"]
_cap_batch_delay = _NS["_cap_batch_delay"]
_normalize_video_pixel_format = _NS["_normalize_video_pixel_format"]
_pvm_select_auto_encoding = _NS["_pvm_select_auto_encoding"]
_wrap_window_source_instance = _NS["_wrap_window_source_instance"]


class FakeStats:
    def __init__(self, events=()):
        self.last_damage_events = list(events)


class FakeWindowSource:
    def __init__(self, image_depth=24, client_bit_depth=24, has_shape=False,
                 encoding="auto", is_OR=False, events=()):
        self.image_depth = image_depth
        self.client_bit_depth = client_bit_depth
        self.has_shape = has_shape
        self.encoding = encoding
        self.is_OR = is_OR
        self.statistics = FakeStats(events)


class FakeBatch:
    def __init__(self, delay, locked=False):
        self.delay = delay
        self.locked = locked


class FakeWindow:
    def __init__(self, is_minimized=False, iconic=False):
        self.is_minimized = is_minimized
        self.iconic = iconic

    def get_property(self, name):
        if name == "iconic":
            return self.iconic
        return False


class XpraStartupDefaultsTests(unittest.TestCase):
    def test_zero_latency_x264_defaults_before_xpra_import(self):
        preset_idx = _SOURCE.index('os.environ.setdefault("XPRA_X264_PRESET", "ultrafast")')
        bframe_idx = _SOURCE.index('os.environ.setdefault("XPRA_B_FRAMES", "0")')
        first_xpra = _SOURCE.index("from xpra.")
        self.assertLess(preset_idx, first_xpra)
        self.assertLess(bframe_idx, first_xpra)


class AutoEncodingPolicyTests(unittest.TestCase):
    def test_small_update_short_circuits_to_rgb(self):
        self.assertEqual(_SMALL_LOSSLESS_PIXELS, 65_536)
        ws = FakeWindowSource()
        called = []

        def orig(*_args):
            called.append(True)
            return "jpeg"

        coding = _pvm_select_auto_encoding(
            ws, orig, 256, 256, {}, "jpeg", ("rgb24", "jpeg"), now_fn=lambda: 10.0
        )
        self.assertEqual(coding, "rgb24")
        self.assertEqual(called, [])

    def test_large_update_calls_orig_and_preserves_scroll_and_video(self):
        ws = FakeWindowSource()
        for preserved in ("scroll", "h264", "vp8", "vp9", "av1"):
            calls = []

            def orig(self_arg, w, h, *_args, _ret=preserved):
                calls.append((w, h))
                return _ret

            coding = _pvm_select_auto_encoding(
                ws, orig, 640, 480, {}, "jpeg", ("rgb24", "jpeg", preserved),
                now_fn=lambda: 20.0,
            )
            self.assertEqual(coding, preserved)
            self.assertEqual(calls, [(640, 480)])

    def test_quiet_jpeg_webp_upgrades_to_rgb_and_burst_stays_lossy(self):
        t = [100.0]
        ws = FakeWindowSource(image_depth=32, client_bit_depth=32)

        def orig_jpeg(*_args):
            return "jpeg"

        def orig_webp(*_args):
            return "webp"

        # 500x400 = 200_000 (> 65_536, <= 1_200_000)
        self.assertEqual(
            _pvm_select_auto_encoding(ws, orig_jpeg, 500, 400, {}, "jpeg", ("rgb32", "jpeg"), now_fn=lambda: t[0]),
            "rgb32",
        )
        # Second update in quiet window: recent = 2 * n -> still quiet
        t[0] += 0.05
        self.assertEqual(
            _pvm_select_auto_encoding(ws, orig_webp, 500, 400, {}, "webp", ("rgb32", "webp"), now_fn=lambda: t[0]),
            "rgb32",
        )
        # Third rapid update: recent = 3 * n > 2 * n -> burst, keep webp
        t[0] += 0.05
        self.assertEqual(
            _pvm_select_auto_encoding(ws, orig_webp, 500, 400, {}, "webp", ("rgb32", "webp"), now_fn=lambda: t[0]),
            "webp",
        )
        # Override-redirect stays lossy even when quiet
        ws_or = FakeWindowSource(is_OR=True)
        self.assertEqual(
            _pvm_select_auto_encoding(ws_or, orig_jpeg, 500, 400, {}, "jpeg", ("rgb24", "jpeg"), now_fn=lambda: 200.0),
            "jpeg",
        )
        # Larger than _QUIET_LOSSLESS_PIXELS stays lossy
        ws_big = FakeWindowSource()
        self.assertGreater(1920 * 1080, _QUIET_LOSSLESS_PIXELS)
        self.assertEqual(
            _pvm_select_auto_encoding(ws_big, orig_jpeg, 1920, 1080, {}, "jpeg", ("rgb24", "jpeg"), now_fn=lambda: 300.0),
            "jpeg",
        )


class PerWindowSerialExecutorTests(unittest.TestCase):
    def test_fifo_per_window_and_parallel_across_windows(self):
        ex = _PerWindowSerialExecutor(max_workers=2)
        try:
            order = []
            order_lock = threading.Lock()
            both_started = threading.Barrier(2, timeout=2.0)

            def make_task(win, seq, use_barrier=False):
                def _run():
                    if use_barrier:
                        both_started.wait()
                    time.sleep(0.01)
                    with order_lock:
                        order.append((win, seq))
                return _run

            # First task on wid 1 and wid 2 must run concurrently to pass the barrier
            ex.submit(("s", 1), make_task(1, 0, use_barrier=True))
            ex.submit(("s", 2), make_task(2, 0, use_barrier=True))

            # Queue multiple follow-ups per window and verify strict FIFO within each
            for i in range(1, 6):
                ex.submit(("s", 1), make_task(1, i))
                ex.submit(("s", 2), make_task(2, i))

            ex.shutdown(wait=True)
            w1 = [seq for win, seq in order if win == 1]
            w2 = [seq for win, seq in order if win == 2]
            self.assertEqual(w1, list(range(6)))
            self.assertEqual(w2, list(range(6)))
        finally:
            ex.shutdown(wait=True)


class BatchDelayCapTests(unittest.TestCase):
    def test_caps_unfocused_visible_unlocked_when_queue_low(self):
        b = FakeBatch(delay=180, locked=False)
        self.assertEqual(_cap_batch_delay(b, FakeWindow(), damage_packet_queue_size=4), 40)
        self.assertEqual(b.delay, 40)

        b_low = FakeBatch(delay=16, locked=False)
        self.assertEqual(_cap_batch_delay(b_low, FakeWindow(), damage_packet_queue_size=0), 16)
        self.assertEqual(b_low.delay, 16)

    def test_respects_locked_congested_and_minimized(self):
        b_locked = FakeBatch(delay=200, locked=True)
        self.assertEqual(_cap_batch_delay(b_locked, FakeWindow(), damage_packet_queue_size=0), 200)
        self.assertEqual(b_locked.delay, 200)

        b_cong = FakeBatch(delay=200, locked=False)
        self.assertEqual(_cap_batch_delay(b_cong, FakeWindow(), damage_packet_queue_size=5), 200)
        self.assertEqual(b_cong.delay, 200)

        b_min = FakeBatch(delay=200, locked=False)
        self.assertEqual(_cap_batch_delay(b_min, FakeWindow(is_minimized=True), damage_packet_queue_size=0), 200)
        self.assertEqual(b_min.delay, 200)

        b_iconic = FakeBatch(delay=200, locked=False)
        self.assertEqual(_cap_batch_delay(b_iconic, FakeWindow(iconic=True), damage_packet_queue_size=0), 200)
        self.assertEqual(b_iconic.delay, 200)


class InstanceWrapTests(unittest.TestCase):
    def test_wrap_window_source_instance_serializes_queue_packet_and_preserves_order(self):
        class FakeConn:
            def __init__(self):
                self.statistics = type("Stats", (), {"compression_work_qsizes": []})()
                self.active_qp = 0
                self.max_active_qp = 0
                self.closed = False
                self.packets = []

            def is_closed(self):
                return self.closed

            def call_in_encode_thread(self, _optional, fn, *args):
                fn(*args)

            def queue_packet(self, pkt):
                self.active_qp += 1
                if self.active_qp > self.max_active_qp:
                    self.max_active_qp = self.active_qp
                time.sleep(0.005)
                self.packets.append(pkt)
                self.active_qp -= 1

        conn = FakeConn()
        ws1 = type("WS", (), {"wid": 1, "call_in_encode_thread": conn.call_in_encode_thread, "queue_packet": conn.queue_packet})()
        ws2 = type("WS", (), {"wid": 2, "call_in_encode_thread": conn.call_in_encode_thread, "queue_packet": conn.queue_packet})()
        ex = _PerWindowSerialExecutor(max_workers=2)
        try:
            self.assertTrue(_wrap_window_source_instance(ws1, ex))
            self.assertTrue(_wrap_window_source_instance(ws2, ex))
            self.assertTrue(getattr(ws1.call_in_encode_thread, "_pvm_parallel", False))
            self.assertTrue(getattr(ws1.queue_packet, "_pvm_locked", False))

            events = []
            ev_lock = threading.Lock()

            def rec(tag):
                with ev_lock:
                    events.append(tag)

            ws1.call_in_encode_thread(False, rec, "w1-frame1")
            ws1.call_in_encode_thread(False, ws1.queue_packet, "w1-p1")
            ws1.call_in_encode_thread(False, rec, "w1-encode_ended")
            ws2.call_in_encode_thread(False, ws2.queue_packet, "w2-p1")
            ex.shutdown(wait=True)

            self.assertEqual([e for e in events if e.startswith("w1-")], ["w1-frame1", "w1-encode_ended"])
            self.assertEqual(conn.max_active_qp, 1)
            self.assertEqual(set(conn.packets), {"w1-p1", "w2-p1"})
            self.assertGreaterEqual(len(conn.statistics.compression_work_qsizes), 4)
        finally:
            ex.shutdown(wait=True)

    def test_source_signature_and_scroll_hook_present(self):
        self.assertIn("other_is_fullscreen, False, is_OR,", _SOURCE)
        self.assertIn("def may_use_scrolling(self, image, options):", _SOURCE)
        self.assertIn("def do_video_encode(self, encoding, image, options):", _SOURCE)
        self.assertIn("get_damage_pixels", _SOURCE)


class VideoPixelFormatTests(unittest.TestCase):
    def _make_img(self, fmt, w=1902, h=1074):
        class FakeImg:
            def __init__(self):
                self.fmt = fmt
                self.w = w
                self.h = h

            def get_pixel_format(self):
                return self.fmt

            def set_pixel_format(self, new_fmt):
                self.fmt = new_fmt

            def get_width(self):
                return self.w

            def get_height(self):
                return self.h

        return FakeImg()

    def test_normal_large_bgra_strips_alpha(self):
        ws = type("WS", (), {"window_type": ("NORMAL",), "is_OR": False, "has_shape": False, "pixel_format": "BGRA"})()
        img = self._make_img("BGRA", 1902, 1074)
        self.assertEqual(_normalize_video_pixel_format(ws, img), "ok")
        self.assertEqual(img.get_pixel_format(), "BGRX")
        self.assertEqual(ws.pixel_format, "BGRX")

    def test_popup_shaped_or_small_bgra_falls_back(self):
        cases = (
            (type("WS", (), {"window_type": ("NORMAL",), "is_OR": True, "has_shape": False, "pixel_format": "BGRA"})(), 400, 400),
            (type("WS", (), {"window_type": ("NORMAL",), "is_OR": False, "has_shape": True, "pixel_format": "BGRA"})(), 400, 400),
            (type("WS", (), {"window_type": ("NORMAL",), "is_OR": False, "has_shape": False, "pixel_format": "BGRA"})(), 120, 120),
            (type("WS", (), {"window_type": ("POPUP_MENU",), "is_OR": False, "has_shape": False, "pixel_format": "BGRA"})(), 400, 400),
        )
        for ws, w, h in cases:
            img = self._make_img("BGRA", w, h)
            self.assertEqual(_normalize_video_pixel_format(ws, img), "fallback")
            self.assertEqual(img.get_pixel_format(), "BGRA")
            self.assertEqual(ws.pixel_format, "BGRA")

    def test_bgrx_untouched(self):
        ws = type("WS", (), {"window_type": ("NORMAL",), "is_OR": False, "has_shape": False, "pixel_format": "BGRX"})()
        img = self._make_img("BGRX", 1902, 1074)
        self.assertEqual(_normalize_video_pixel_format(ws, img), "ok")
        self.assertEqual(img.get_pixel_format(), "BGRX")


class SharpEncodingPolicyHookTests(unittest.TestCase):
    def test_disables_av_delay_defaults_qdp_options_and_gates_scrolling(self):
        import types

        install = _load_install_sharp_policy()

        class DummyWindowSource:
            def update_encoding_options(self, force_reload=False):
                self._rgb_auto_threshold = 0

            def do_get_auto_encoding(self, w, h, options, current_encoding, encoding_options):
                return current_encoding

        qdp_calls = []

        class DummyWindowVideoSource(DummyWindowSource):
            def get_frame_encode_delay(self, options):
                return 245

            def queue_damage_packet(self, packet, damage_time, process_damage_time, options):
                qdp_calls.append((packet, damage_time, process_damage_time, options))

            def may_use_scrolling(self, image, options):
                return False

            def do_video_encode(self, encoding, image, options):
                return ()

        class DummyVideoSubregion:
            def init_vars(self):
                self.non_max_wait = 150

        class FakeTypedict(dict):
            def boolget(self, key, default=False):
                return bool(self.get(key, default))

        fake_mod = types.ModuleType("xpra.server.window.video_compress")
        fake_mod.WindowVideoSource = DummyWindowVideoSource
        fake_vs_mod = types.ModuleType("xpra.server.window.video_subregion")
        fake_vs_mod.VideoSubregion = DummyVideoSubregion
        fake_obj_mod = types.ModuleType("xpra.util.objects")
        fake_obj_mod.typedict = FakeTypedict

        saved = {}
        for name, mod in (
            ("xpra.server.window.video_compress", fake_mod),
            ("xpra.server.window.video_subregion", fake_vs_mod),
            ("xpra.util.objects", fake_obj_mod),
        ):
            saved[name] = sys.modules.get(name)
            sys.modules[name] = mod

        install.__globals__["WindowSource"] = DummyWindowSource
        try:
            install()
            vws = DummyWindowVideoSource()
            self.assertEqual(vws.get_frame_encode_delay({}), 0)

            vws.queue_damage_packet("pkt", 1.0, 1.1)
            self.assertEqual(qdp_calls[-1][:3], ("pkt", 1.0, 1.1))
            default_opts = qdp_calls[-1][3]
            self.assertIsInstance(default_opts, FakeTypedict)
            self.assertFalse(default_opts.boolget("auto_refresh"))

            vws.queue_damage_packet("pkt2", 2.0, 2.1, {"k": "v"})
            self.assertEqual(qdp_calls[-1], ("pkt2", 2.0, 2.1, {"k": "v"}))

            vs = DummyVideoSubregion()
            vs.init_vars()
            self.assertEqual(vs.non_max_wait, 0)

            img = type("Img", (), {"get_width": lambda s: 800, "get_height": lambda s: 600})()
            vws.supports_scrolling = False
            vws.content_types = ()
            vws._pvm_px_hist = [(1.0, 100000), (1.1, 100000)]
            vws.last_scroll_event = 0.0
            vws.may_use_scrolling(img, {})
            self.assertEqual(vws.last_scroll_event, 0.0)

            vws.supports_scrolling = True
            vws.may_use_scrolling(img, {})
            self.assertGreater(vws.last_scroll_event, 0.0)
        finally:
            for name, old_mod in saved.items():
                if old_mod is None:
                    sys.modules.pop(name, None)
                else:
                    sys.modules[name] = old_mod


if __name__ == "__main__":
    unittest.main()
