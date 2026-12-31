# pvm adds this file next to the client's xpra/__init__.pyc; Python loads a
# source file before compiled code of the same name.
#
# When spawned with PVM_CURSOR_FEEDBACK="<ppid>,<event_name>" and
# STARTF_FORCEONFEEDBACK, this process exits as soon as it initializes its GUI
# thread and either the parent process exits or the stop event is signaled
# (capped at 6.5s). Doing this before importing any xpra submodule keeps
# feedback latency minimal and avoids polluting Xpra_cmd.exe or audio helpers.
import os

_pvm_fb = os.environ.get("PVM_CURSOR_FEEDBACK", "")
if _pvm_fb:
    try:
        import ctypes
        from ctypes import wintypes

        _ppid_s, _sep, _ev_name = _pvm_fb.partition(",")
        _ppid = int(_ppid_s) if _sep else 0
        _SYNCHRONIZE = 0x00100000
        _WAIT_MS = 6500

        _user32 = ctypes.WinDLL("user32")
        _user32.IsGUIThread.argtypes = [wintypes.BOOL]
        _user32.IsGUIThread.restype = wintypes.BOOL
        _user32.IsGUIThread(True)

        _kernel32 = ctypes.WinDLL("kernel32")
        _kernel32.OpenProcess.argtypes = [wintypes.DWORD, wintypes.BOOL, wintypes.DWORD]
        _kernel32.OpenProcess.restype = wintypes.HANDLE
        _kernel32.OpenEventW.argtypes = [wintypes.DWORD, wintypes.BOOL, wintypes.LPCWSTR]
        _kernel32.OpenEventW.restype = wintypes.HANDLE
        _kernel32.WaitForMultipleObjects.argtypes = [
            wintypes.DWORD,
            ctypes.POINTER(wintypes.HANDLE),
            wintypes.BOOL,
            wintypes.DWORD,
        ]
        _kernel32.WaitForMultipleObjects.restype = wintypes.DWORD
        _kernel32.CloseHandle.argtypes = [wintypes.HANDLE]
        _kernel32.CloseHandle.restype = wintypes.BOOL

        _handles = []
        if _ppid > 0:
            _hp = _kernel32.OpenProcess(_SYNCHRONIZE, False, _ppid)
            if _hp:
                _handles.append(_hp)
        if _ev_name:
            _he = _kernel32.OpenEventW(_SYNCHRONIZE, False, _ev_name)
            if _he:
                _handles.append(_he)
        if _handles:
            try:
                _arr = (wintypes.HANDLE * len(_handles))(*_handles)
                _kernel32.WaitForMultipleObjects(len(_handles), _arr, False, _WAIT_MS)
            finally:
                for _h in _handles:
                    _kernel32.CloseHandle(_h)
    except Exception:
        pass
    os._exit(0)

import marshal

with open(os.path.join(os.path.dirname(__file__), "__init__.pyc"), "rb") as _f:
    exec(marshal.loads(_f.read()[16:]), globals())
