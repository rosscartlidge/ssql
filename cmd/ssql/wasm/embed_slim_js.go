//go:build slim && js

// The playground is the slim engine, so it cannot embed itself; but the
// page that runs it has the engine's bytes. It hands them over as the
// global ssqlEngineKit (gzipped and base64, with the JS files the explore
// page needs), and `to explore` in the playground then makes the same
// page a CLI build makes (2026-11-30: a playground explore page had no
// ssql in it). Without the global — another host, or a page still
// preparing it — `to explore` makes the light page and says so.
package wasm

import "syscall/js"

// Engine returns the kit the page handed over, if it is whole.
func Engine() (Kit, bool) {
	g := js.Global().Get("ssqlEngineKit")
	if g.Type() != js.TypeObject {
		return Kit{}, false
	}
	get := func(name string) string {
		v := g.Get(name)
		if v.Type() != js.TypeString {
			return ""
		}
		return v.String()
	}
	k := Kit{
		WasmExecJS:   get("wasmExec"),
		FsPolyfillJS: get("fsPolyfill"),
		SsqlUIJS:     get("ssqlUI"),
		WasmGzBase64: get("wasmGzBase64"),
	}
	if k.WasmExecJS == "" || k.FsPolyfillJS == "" || k.SsqlUIJS == "" || k.WasmGzBase64 == "" {
		return Kit{}, false
	}
	return k, true
}
