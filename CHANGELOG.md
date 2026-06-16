# Changelog

All notable changes to sasso-go are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project aims
to follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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
