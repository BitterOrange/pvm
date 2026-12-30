package xinput

import _ "embed"

// Source is preloaded into Xtigervnc to expose a virtual XInput 2.2
// XIDirectTouch touchscreen; see pvm_xinput.c.
//
//go:embed pvm_xinput.c
var Source string

// MesaScopeSource is preloaded into Chromium/Electron apps launched with
// --gpu gl so Mesa GL overrides do not leak into child processes; see
// pvm_mesa_scope.c.
//
//go:embed pvm_mesa_scope.c
var MesaScopeSource string
