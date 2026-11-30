package wasm

// Kit is what an explore page needs to run ssql itself: the engine,
// gzipped and base64 (the page decompresses it with
// DecompressionStream('gzip')), and the JS the page runs it with.
type Kit struct {
	WasmExecJS   string
	FsPolyfillJS string
	SsqlUIJS     string
	WasmGzBase64 string
}
