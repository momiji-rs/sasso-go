# sasso-go

A **pure-Go (no cgo)** binding to the [sasso](https://github.com/momiji-rs/rust-sass)
SCSS-to-CSS compiler. It embeds the sasso WebAssembly module and runs it with
[wazero](https://github.com/tetratelabs/wazero), so it has **no native
dependencies**, needs **no C toolchain**, and builds with `CGO_ENABLED=0`. The
resulting binaries are fully static and trivially cross-compile to any target Go
and wazero support.

```
go get github.com/momiji-rs/sasso-go
```

## Usage

```go
package main

import (
	"fmt"
	"log"

	sasso "github.com/momiji-rs/sasso-go"
)

func main() {
	css, err := sasso.Compile(`.a { .b { color: #336699 } }`)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(css)
	// .a .b {
	//   color: #336699;
	// }

	// Compressed output:
	min, _ := sasso.Compile(`.a{color:#336699}`, sasso.WithStyle(sasso.Compressed))
	fmt.Println(min) // .a{color:#369}
}
```

A Sass error is returned as a `*sasso.Error`:

```go
_, err := sasso.Compile("a { color: ")
var se *sasso.Error
if errors.As(err, &se) {
	fmt.Println("sass error:", se.Message)
}
```

### Source maps

```go
res, err := sasso.CompileWithSourceMap(".a { color: red }")
// res.CSS        -> the CSS string
// res.SourceMap  -> source-map v3 JSON (includes the original source content)
```

## Why pure Go?

- **No cgo, no C compiler.** Just `go get` and build.
- **`CGO_ENABLED=0` and cross-compilation work out of the box** — produce a
  static `linux/amd64`, `linux/arm64`, `windows/amd64`, `darwin/arm64`, ... binary
  from any host, no cross C toolchain.
- **One self-contained dependency** (wazero, itself pure Go).
- **Fast.** Once the runtime is warm, a compile is on the order of microseconds —
  on the test machine roughly a thousand times faster than spawning the
  `dart-sass` CLI once per compile.

## Scope and limitations

This binding is **string-in / CSS-out**: it compiles a single SCSS source string
into CSS. The embedded wasm module is freestanding and has **no filesystem
access**, so the following are *not* supported here:

- `@use` / `@import` that load **other files**
- custom importers / load paths

If you need file-based loading or a custom importer, use the sasso **C ABI**
(cgo) or a binding built on it. For the common "compile this stylesheet" case,
the wasm path is all you need — inline `@use`/`@import` of built-in modules
(`sass:math`, `sass:color`, ...) and everything that operates on a single source
string works.

### Startup cost

wazero's optimizing compiler translates the embedded ~2 MB wasm to machine code
on first use — a one-time cost of roughly **a second** on the first `Compile`,
after which each compile takes tens of microseconds. The runtime is initialized
lazily and kept alive for the life of the process, so you pay it once per
process.

**To avoid paying it even once per process, cache the compiled module on disk**
with `UseCompilationCache` — the first run ever populates the cache (~1 s); every
later process start reads the cached machine code and is ready in ~20–30 ms:

```go
cacheDir, _ := os.UserCacheDir()
sasso.UseCompilationCache(filepath.Join(cacheDir, "sasso-go")) // before the first Compile
```

Alternatively, for short-lived one-shot processes, opt into wazero's
**interpreter** (no machine-code compilation), which starts ~10× faster at the
cost of slower per-compile throughput:

```go
sasso.UseInterpreter(true) // call once, before the first Compile
```

| Engine                                | Cold start | Warm per-compile |
| ------------------------------------- | ---------- | ---------------- |
| Optimizing compiler (default)         | ~1 s       | ~tens of µs      |
| Optimizing compiler + `UseCompilationCache` | ~20 ms (after first run) | ~tens of µs |
| Interpreter (`UseInterpreter`)        | ~80 ms     | ~ms              |

(Numbers are order-of-magnitude on an Apple M2 Max; your mileage varies.)

### Concurrency

A single shared wasm instance backs the package and is guarded by a mutex.
`Compile` is safe to call from multiple goroutines, but calls are serialized.

## Versioning

`sasso-go` has its own version, which floats independently and pins a specific
sasso core (the embedded wasm). This release bundles **sasso core 0.23.2**
(`sasso.CompilerVersion`); the package version is reported by `sasso.Version()`.

## License

Dual-licensed under either of [MIT](LICENSE-MIT) or [Apache-2.0](LICENSE-APACHE)
at your option, matching the sasso core.
