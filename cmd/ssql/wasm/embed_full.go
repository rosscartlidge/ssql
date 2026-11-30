//go:build !slim

// Package wasm embeds the explore engine: the SAME slim playground WASM
// (gzipped) plus its JS support files. Refresh with: make explore-wasm.
// The old TinyGo mini-engine — a third, untested implementation of ssql
// semantics — was removed in DFC107; explore now runs the real engine.
package wasm

import (
	_ "embed"
	"encoding/base64"
)

//go:embed ssql-playground.wasm.gz
var wasmGz []byte

//go:embed wasm_exec.js
var wasmExecJS string

//go:embed fs-polyfill.js
var fsPolyfillJS string

//go:embed ssql-ui.js
var ssqlUIJS string

// Engine returns the embedded engine: a full build always carries one.
func Engine() (Kit, bool) {
	return Kit{
		WasmExecJS:   wasmExecJS,
		FsPolyfillJS: fsPolyfillJS,
		SsqlUIJS:     ssqlUIJS,
		WasmGzBase64: base64.StdEncoding.EncodeToString(wasmGz),
	}, true
}
