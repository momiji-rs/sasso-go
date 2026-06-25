// Package sasso is a pure-Go (no cgo) binding to the sasso SCSS-to-CSS
// compiler.
//
// It embeds the sasso WebAssembly module and runs it with the wazero runtime,
// so it has no native dependencies, requires no C toolchain, and builds with
// CGO_ENABLED=0. That makes the resulting binaries fully static and trivial to
// cross-compile to any target Go and wazero support.
//
// # Usage
//
//	css, err := sasso.Compile(".a { .b { color: #336699 } }")
//	if err != nil {
//		log.Fatal(err)
//	}
//	fmt.Print(css)
//
// Choose the output style with WithStyle:
//
//	css, _ := sasso.Compile(src, sasso.WithStyle(sasso.Compressed))
//
// A Sass error (bad syntax, undefined variable, ...) is reported as an *Error.
//
// # Scope
//
// This binding is self-contained string-in / CSS-out: it compiles a single
// SCSS source string into CSS. The embedded wasm module is freestanding and has
// no filesystem access, so @use / @import that load other files and custom
// importers are NOT supported here. If you need file-based loading or a custom
// importer, use the sasso C ABI (cgo) or a binding built on it (for example
// sasso-python / sasso-ruby). For most "compile this stylesheet" use cases the
// wasm path is all you need.
//
// # Concurrency
//
// A single shared wasm instance backs the package and is guarded by a mutex, so
// Compile is safe to call from multiple goroutines, but calls are serialized.
//
// # Versioning
//
// sasso-go has its own version (see Version) that floats independently and pins
// a specific sasso core (see CompilerVersion), which is the version of the
// bundled wasm module.
package sasso

import (
	"context"
	_ "embed"
	"encoding/binary"
	"fmt"
	"os"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// version is the sasso-go module version.
const version = "0.1.2"

// CompilerVersion is the version of the bundled sasso core (the wasm module).
// The wasm module does not export a version string, so this is tracked here and
// updated whenever the embedded sasso.wasm is refreshed.
const CompilerVersion = "0.6.3"

// Version returns the sasso-go package version. sasso-go's version floats
// independently of the bundled compiler; see CompilerVersion for the core it
// pins.
func Version() string { return version }

//go:embed sasso.wasm
var wasmBinary []byte

// Style selects the CSS output style.
type Style int

const (
	// Expanded is dart-sass's default human-readable output.
	Expanded Style = iota
	// Compressed minifies the output (no whitespace, short hex, ...).
	Compressed
)

// Error is returned when the Sass compiler reports an error (syntax error,
// undefined variable, and so on). Its Message is the compiler's diagnostic.
type Error struct {
	Message string
}

func (e *Error) Error() string { return e.Message }

// options holds the decoded option set.
type options struct {
	style Style
}

// Option configures a Compile call.
type Option func(*options)

// WithStyle sets the output style (Expanded or Compressed). The default is
// Expanded.
func WithStyle(s Style) Option {
	return func(o *options) { o.style = s }
}

// Result bundles the CSS and the source map produced by CompileWithSourceMap.
type Result struct {
	CSS       string
	SourceMap []byte
}

// engine holds the long-lived wazero runtime and the single sasso module
// instance. It is initialized lazily on first use and kept alive for the life
// of the process.
type engine struct {
	runtime wazero.Runtime
	mod     api.Module

	alloc    api.Function
	free     api.Function
	compile2 api.Function
}

var (
	eng     *engine
	engOnce sync.Once
	engErr  error

	// mu serializes access to the single, non-reentrant wasm instance.
	mu sync.Mutex

	// useInterpreter selects wazero's interpreter over its optimizing compiler.
	// It must be set before the first Compile (the engine is built once). The
	// default (false) gives the fastest per-compile throughput at the cost of a
	// ~1s one-time module-compilation; the interpreter trades that for a ~10x
	// faster cold start but ~100x slower per-compile, which suits short-lived
	// CLIs doing only a handful of compiles. Guarded by mu for the
	// before-first-compile race.
	useInterpreter bool

	// compilationCacheDir, when non-empty, persists wazero's compiled module to
	// disk so the ~1s one-time module compilation is paid only once, ever:
	// subsequent process starts read the cached machine code (~20ms). Set before
	// the first Compile; guarded by mu for the before-first-compile race.
	compilationCacheDir string
)

// UseInterpreter selects wazero's interpreter engine instead of its default
// optimizing compiler. Call it once before the first Compile; calling it after
// the engine is built has no effect.
//
// Trade-off: the optimizing compiler (default) compiles the embedded wasm to
// machine code, which costs roughly a second of one-time startup but then runs
// each Compile in tens of microseconds. The interpreter starts about ten times
// faster but runs each Compile a couple of orders of magnitude slower. Prefer
// the interpreter for short-lived processes (a CLI compiling a few files);
// prefer the default for servers or batch jobs that compile many times.
func UseInterpreter(b bool) {
	mu.Lock()
	useInterpreter = b
	mu.Unlock()
}

// UseCompilationCache persists wazero's compiled wasm module to an on-disk cache
// in dir, so the optimizing compiler's one-time module compilation (~1s, see
// [UseInterpreter]) is paid only ONCE, ever — across process restarts. The first
// run with a given dir populates the cache; every subsequent start reads the
// cached machine code and is ready in roughly 20ms. The cache is keyed by the
// wazero version and the module's content, so stale entries are ignored
// automatically and the dir is safe to share across sasso-go versions.
//
// Call it once before the first Compile (the engine is built once); calling it
// afterward has no effect. An empty dir disables the cache (the default). A dir
// that can't be created surfaces as an error from the first Compile. A good
// choice is a subdirectory of [os.UserCacheDir].
func UseCompilationCache(dir string) {
	mu.Lock()
	compilationCacheDir = dir
	mu.Unlock()
}

// loadEngine instantiates the wasm module exactly once.
func loadEngine() (*engine, error) {
	engOnce.Do(func() {
		ctx := context.Background()

		mu.Lock()
		interp := useInterpreter
		cacheDir := compilationCacheDir
		mu.Unlock()

		var cfg wazero.RuntimeConfig
		if interp {
			cfg = wazero.NewRuntimeConfigInterpreter()
		} else {
			cfg = wazero.NewRuntimeConfig()
		}
		if cacheDir != "" {
			cache, err := wazero.NewCompilationCacheWithDir(cacheDir)
			if err != nil {
				engErr = fmt.Errorf("sasso: compilation cache dir %q: %w", cacheDir, err)
				return
			}
			cfg = cfg.WithCompilationCache(cache)
		}
		r := wazero.NewRuntimeWithConfig(ctx, cfg)

		// The module imports four host callbacks under the "sasso_host" module
		// (see registerHostModule); they must be satisfied before instantiation
		// even though this binding only ever triggers host_warn.
		if err := registerHostModule(ctx, r); err != nil {
			engErr = err
			_ = r.Close(ctx)
			return
		}

		compiled, err := r.CompileModule(ctx, wasmBinary)
		if err != nil {
			engErr = fmt.Errorf("sasso: compile wasm module: %w", err)
			_ = r.Close(ctx)
			return
		}

		// A cdylib has no _start; pass no start functions.
		mod, err := r.InstantiateModule(ctx, compiled,
			wazero.NewModuleConfig().WithStartFunctions())
		if err != nil {
			engErr = fmt.Errorf("sasso: instantiate wasm module: %w", err)
			_ = r.Close(ctx)
			return
		}

		e := &engine{
			runtime:  r,
			mod:      mod,
			alloc:    mod.ExportedFunction("sasso_alloc"),
			free:     mod.ExportedFunction("sasso_free"),
			compile2: mod.ExportedFunction("sasso_compile2"),
		}
		if e.alloc == nil || e.free == nil || e.compile2 == nil {
			engErr = fmt.Errorf("sasso: wasm module is missing required exports")
			_ = r.Close(ctx)
			return
		}
		eng = e
	})
	return eng, engErr
}

// registerHostModule installs the "sasso_host" import module the wasm requires.
// The compiler always installs a warning handler (so host_warn fires for
// @warn/@debug/deprecation diagnostics even on a plain compile), but this
// binding disables the importer and registers no custom functions, so
// host_canonicalize/host_load/host_call_function are never reached. They are
// inert stubs that exist only to satisfy the imports at instantiation time,
// returning the "not handled" sentinel (0).
func registerHostModule(ctx context.Context, r wazero.Runtime) error {
	_, err := r.NewHostModuleBuilder("sasso_host").
		NewFunctionBuilder().WithFunc(hostWarn).Export("host_warn").
		NewFunctionBuilder().WithFunc(
		func(_ context.Context, _ api.Module, _, _, _, _, _ uint32) uint32 { return 0 },
	).Export("host_call_function").
		NewFunctionBuilder().WithFunc(
		func(_ context.Context, _ api.Module, _, _, _, _, _, _, _ uint32) uint32 { return 0 },
	).Export("host_canonicalize").
		NewFunctionBuilder().WithFunc(
		func(_ context.Context, _ api.Module, _, _, _, _ uint32) uint32 { return 0 },
	).Export("host_load").
		Instantiate(ctx)
	if err != nil {
		return fmt.Errorf("sasso: register host module: %w", err)
	}
	return nil
}

// hostWarn receives @warn/@debug/deprecation diagnostics from the compiler and
// surfaces the pre-formatted message on stderr, matching dart-sass's default.
// The wire format (see make_host_warn in the wasm crate) is a fixed header
// [kind u8][deprecation u8][line u32 LE] followed by four length-prefixed UTF-8
// strings: id, url, message, formatted. Parsing is fully bounds-checked so a
// malformed buffer is ignored rather than aborting an otherwise-good compile.
func hostWarn(_ context.Context, m api.Module, bufPtr, bufLen uint32) {
	buf, ok := m.Memory().Read(bufPtr, bufLen)
	if !ok {
		return
	}
	if formatted, ok := warnFormatted(buf); ok && formatted != "" {
		fmt.Fprintln(os.Stderr, formatted)
	}
}

// warnFormatted extracts the last length-prefixed string (the "formatted"
// message) from a host_warn buffer, or ok=false on any truncation.
func warnFormatted(buf []byte) (string, bool) {
	// Fixed header: kind(1) + deprecation(1) + line(4) = 6 bytes.
	off := 6
	if len(buf) < off {
		return "", false
	}
	var last string
	for i := 0; i < 4; i++ { // id, url, message, formatted
		if off+4 > len(buf) {
			return "", false
		}
		n := binary.LittleEndian.Uint32(buf[off : off+4])
		off += 4
		if uint64(off)+uint64(n) > uint64(len(buf)) {
			return "", false
		}
		last = string(buf[off : off+int(n)])
		off += int(n)
	}
	return last, true
}

// allocOne calls sasso_alloc and returns the pointer.
func (e *engine) allocOne(ctx context.Context, n uint32) (uint32, error) {
	res, err := e.alloc.Call(ctx, uint64(n))
	if err != nil {
		return 0, fmt.Errorf("sasso: alloc(%d): %w", n, err)
	}
	return uint32(res[0]), nil
}

// freeOne calls sasso_free.
func (e *engine) freeOne(ctx context.Context, ptr, n uint32) {
	if n == 0 {
		return
	}
	// Best effort; a free failure should not mask a successful compile.
	_, _ = e.free.Call(ctx, uint64(ptr), uint64(n))
}

func compressedFlag(o options) uint64 {
	if o.style == Compressed {
		return 1
	}
	return 0
}

// Compile compiles an SCSS source string and returns the resulting CSS.
//
// On a Sass error the returned error is an *Error carrying the compiler's
// diagnostic message.
func Compile(scss string, opts ...Option) (string, error) {
	var o options
	for _, fn := range opts {
		fn(&o)
	}

	e, err := loadEngine()
	if err != nil {
		return "", err
	}

	mu.Lock()
	defer mu.Unlock()

	ctx := context.Background()
	in := []byte(scss)
	inLen := uint32(len(in))

	var inPtr uint32
	if inLen > 0 {
		inPtr, err = e.allocOne(ctx, inLen)
		if err != nil {
			return "", err
		}
		defer e.freeOne(ctx, inPtr, inLen)
		if !e.mod.Memory().Write(inPtr, in) {
			return "", fmt.Errorf("sasso: failed to write input into wasm memory")
		}
	}

	// 8-byte scratch: [out_len u32][ok u8].
	scratch, err := e.allocOne(ctx, 8)
	if err != nil {
		return "", err
	}
	defer e.freeOne(ctx, scratch, 8)

	res, err := e.compile2.Call(ctx,
		uint64(inPtr), uint64(inLen),
		compressedFlag(o), // compressed
		0,                 // syntax: 0 = SCSS
		0,                 // use_importer: 0 = disabled (freestanding, no file imports)
		0, 0,              // url_ptr, url_len: none
		0, // want_map: 0
		0, // include_sources: 0
		1, // charset: 1 = dart-sass default (emit @charset/BOM for non-ASCII)
		uint64(scratch), uint64(scratch+4))
	if err != nil {
		return "", fmt.Errorf("sasso: compile call: %w", err)
	}
	outPtr := uint32(res[0])

	// Re-fetch memory: the compile call may have grown it.
	mem := e.mod.Memory()
	outLen, ok := mem.ReadUint32Le(scratch)
	if !ok {
		return "", fmt.Errorf("sasso: failed to read output length")
	}
	okByte, ok := mem.ReadByte(scratch + 4)
	if !ok {
		return "", fmt.Errorf("sasso: failed to read ok flag")
	}

	out := readCopy(mem, outPtr, outLen)
	e.freeOne(ctx, outPtr, outLen)

	if okByte != 1 {
		return "", &Error{Message: string(out)}
	}
	return string(out), nil
}

// CompileWithSourceMap compiles SCSS and also returns a source map (JSON).
//
// The returned Result.CSS is the CSS and Result.SourceMap is the source-map
// JSON. The source map includes the original source content. On a Sass error
// the returned error is an *Error.
func CompileWithSourceMap(scss string, opts ...Option) (Result, error) {
	var o options
	for _, fn := range opts {
		fn(&o)
	}

	e, err := loadEngine()
	if err != nil {
		return Result{}, err
	}

	mu.Lock()
	defer mu.Unlock()

	ctx := context.Background()
	in := []byte(scss)
	inLen := uint32(len(in))

	var inPtr uint32
	if inLen > 0 {
		inPtr, err = e.allocOne(ctx, inLen)
		if err != nil {
			return Result{}, err
		}
		defer e.freeOne(ctx, inPtr, inLen)
		if !e.mod.Memory().Write(inPtr, in) {
			return Result{}, fmt.Errorf("sasso: failed to write input into wasm memory")
		}
	}

	scratch, err := e.allocOne(ctx, 8)
	if err != nil {
		return Result{}, err
	}
	defer e.freeOne(ctx, scratch, 8)

	res, err := e.compile2.Call(ctx,
		uint64(inPtr), uint64(inLen),
		compressedFlag(o), // compressed
		0,                 // syntax: 0 = SCSS
		0,                 // use_importer: 0 = disabled
		0, 0,              // url_ptr, url_len: none
		1, // want_map: 1 (framed result: [cssLen u32][css][map])
		1, // include_sources: 1 (embed sourcesContent)
		1, // charset: dart-sass default
		uint64(scratch), uint64(scratch+4))
	if err != nil {
		return Result{}, fmt.Errorf("sasso: compile (source map) call: %w", err)
	}
	outPtr := uint32(res[0])

	mem := e.mod.Memory()
	outLen, ok := mem.ReadUint32Le(scratch)
	if !ok {
		return Result{}, fmt.Errorf("sasso: failed to read output length")
	}
	okByte, ok := mem.ReadByte(scratch + 4)
	if !ok {
		return Result{}, fmt.Errorf("sasso: failed to read ok flag")
	}

	out := readCopy(mem, outPtr, outLen)
	e.freeOne(ctx, outPtr, outLen)

	if okByte != 1 {
		return Result{}, &Error{Message: string(out)}
	}

	// Success framing: [cssLen u32 LE][css bytes][sourceMap JSON bytes].
	if len(out) < 4 {
		return Result{}, fmt.Errorf("sasso: malformed source-map result (len %d)", len(out))
	}
	cssLen := binary.LittleEndian.Uint32(out[:4])
	if int(cssLen) > len(out)-4 {
		return Result{}, fmt.Errorf("sasso: malformed source-map result (cssLen %d > %d)", cssLen, len(out)-4)
	}
	css := string(out[4 : 4+cssLen])
	sm := make([]byte, len(out)-4-int(cssLen))
	copy(sm, out[4+cssLen:])
	return Result{CSS: css, SourceMap: sm}, nil
}

// readCopy reads length bytes at ptr and returns a Go-owned copy (mem.Read
// returns a view into wasm memory that must not outlive a free / memory grow).
func readCopy(mem api.Memory, ptr, length uint32) []byte {
	if length == 0 {
		return nil
	}
	view, ok := mem.Read(ptr, length)
	if !ok {
		return nil
	}
	out := make([]byte, length)
	copy(out, view)
	return out
}
