# Changelog

All notable changes to sasso-go are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project aims
to follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.2.0] - 2026-12-15

### Changed

- Embed the speed build of [sasso 0.23.2](https://www.npmjs.com/package/sasso/v/0.23.2)
  in place of 0.6.3. The Go API is unchanged. The compiler now rejects
  additional argument errors and invalid extensions across media queries.
  See the [compiler changelog](https://github.com/momiji-rs/sasso/blob/v0.23.2/CHANGELOG.md)
  for changes to CSS output and diagnostics.
- Both compile paths use the 14-argument `sasso_compile2` interface with
  Unicode diagnostics enabled. Source maps still embed the source text.

## [0.1.2] - 2026-06-25

Refreshes the embedded wasm to **sasso core 0.6.3** (was 0.6.1), adopting the
core's byte-for-byte dart-sass trailing-newline parity, and updates the binding
to the core's current wasm ABI.

### Fixed

- `Compile` / `CompileWithSourceMap` no longer return a trailing newline. The
  wasm binding compiles in-process, so — like dart-sass's `compileString().css`
  and unlike the `sass` CLI — the output is not terminated with `\n`, for both
  expanded and compressed styles. If you wrote the result straight to a `.css`
  file and relied on the newline, append it yourself: `css + "\n"`.

### Changed

- Refresh the embedded `sasso.wasm` to the **sasso core 0.6.3** speed build and
  bump `CompilerVersion` to `0.6.3`.
- Adapt the wazero FFI to the core's current wasm ABI: a single `sasso_compile2`
  entry point (was separate `sasso_compile` / `sasso_compile_map`) and a small
  `sasso_host` import module for the compiler's host callbacks. `@warn`/`@debug`/
  deprecation diagnostics are now surfaced on stderr (matching dart-sass);
  importer and custom-function callbacks remain out of scope for the wasm binding.

## [0.1.1] - 2026-06-16

### Added

- `UseCompilationCache(dir)` — persist wazero's compiled module to an on-disk
  cache so the optimizing compiler's one-time ~1s module compilation is paid
  only once, ever. Measured: first run ~920ms (populates the cache), every
  subsequent process start ~20–30ms. Bundled core unchanged (0.6.1).

## [0.1.0] - 2026-06-15

Initial release.

- Pure-Go (no cgo) binding to the sasso SCSS-to-CSS compiler, running the
  embedded sasso WebAssembly module via [wazero](https://github.com/tetratelabs/wazero).
- Bundles **sasso core 0.6.1** (speed build of the freestanding
  `wasm32-unknown-unknown` module).
- `Compile(scss, ...Option) (string, error)` — string-in / CSS-out compilation;
  Sass errors are returned as `*Error`.
- `WithStyle(Expanded | Compressed)` output-style option.
- `CompileWithSourceMap` returning a `Result{CSS, SourceMap}` (source-map v3
  JSON including source content).
- `UseInterpreter(bool)` to opt into wazero's interpreter (faster cold start,
  slower per-compile) for short-lived processes.
- `Version()` and the `CompilerVersion` constant.
- Builds with `CGO_ENABLED=0`; cross-compiles to all targets Go and wazero
  support.

### Known limitations

- String-in / CSS-out only: the embedded wasm has no filesystem access, so
  `@use` / `@import` of other **files** and custom importers are not supported.
  Use the sasso C ABI (cgo) for file-based loading.
