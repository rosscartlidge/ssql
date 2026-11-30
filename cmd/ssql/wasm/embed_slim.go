//go:build slim && !js

// Slim builds outside a browser (WebVM, the FAQ's jail, WASI) carry no
// engine: a wasm cannot embed itself, and slim exists to be small. `to
// explore` makes the light page there, and says so.
package wasm

// Engine reports that there is no engine to embed.
func Engine() (Kit, bool) { return Kit{}, false }
