package sasso

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

func TestCompile(t *testing.T) {
	tests := []struct {
		name    string
		scss    string
		opts    []Option
		want    string
		wantErr bool
	}{
		{
			name: "nested expanded",
			scss: ".a { .b { color: #336699 } }",
			want: ".a .b {\n  color: #336699;\n}",
		},
		{
			name: "compressed shortens hex",
			scss: ".a{color:#336699}",
			opts: []Option{WithStyle(Compressed)},
			want: ".a{color:#369}",
		},
		{
			name: "expanded explicit style",
			scss: ".a{color:#336699}",
			opts: []Option{WithStyle(Expanded)},
			want: ".a {\n  color: #336699;\n}",
		},
		{
			name: "variables and math",
			scss: "$w: 10px; .x { width: $w * 2; }",
			want: ".x {\n  width: 20px;\n}",
		},
		{
			name: "empty input",
			scss: "",
			want: "",
		},
		{
			name:    "syntax error",
			scss:    "a { color: ",
			wantErr: true,
		},
		{
			name:    "undefined variable",
			scss:    ".a { color: $nope; }",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Compile(tt.scss, tt.opts...)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Compile(%q) = %q, want error", tt.scss, got)
				}
				var se *Error
				if !errors.As(err, &se) {
					t.Fatalf("Compile(%q) error = %T, want *sasso.Error", tt.scss, err)
				}
				if se.Message == "" {
					t.Fatalf("Compile(%q): *Error has empty Message", tt.scss)
				}
				return
			}
			if err != nil {
				t.Fatalf("Compile(%q) unexpected error: %v", tt.scss, err)
			}
			if got != tt.want {
				t.Fatalf("Compile(%q) = %q, want %q", tt.scss, got, tt.want)
			}
		})
	}
}

// TestNoTrailingNewline guards the dart-sass library-API parity: the wasm
// binding compiles in-process, so — like dart-sass's compileString().css and
// unlike the `sass` CLI — its output is NOT terminated with a newline, for both
// expanded and compressed styles. (Bundled core >= 0.6.3 fixed this.)
func TestNoTrailingNewline(t *testing.T) {
	expanded, err := Compile(".a { color: red }")
	if err != nil {
		t.Fatal(err)
	}
	if want := ".a {\n  color: red;\n}"; expanded != want {
		t.Fatalf("expanded = %q, want %q (no trailing newline)", expanded, want)
	}
	compressed, err := Compile(".a { color: red }", WithStyle(Compressed))
	if err != nil {
		t.Fatal(err)
	}
	if want := ".a{color:red}"; compressed != want {
		t.Fatalf("compressed = %q, want %q (no trailing newline)", compressed, want)
	}
}

func TestErrorIsError(t *testing.T) {
	_, err := Compile("a { color: ")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "") || err.Error() == "" {
		t.Fatalf("error message should be non-empty, got %q", err.Error())
	}
	var se *Error
	if !errors.As(err, &se) {
		t.Fatalf("want *sasso.Error, got %T", err)
	}
}

func TestCompileWithSourceMap(t *testing.T) {
	r, err := CompileWithSourceMap(".a { color: red; }")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := ".a {\n  color: red;\n}"
	if r.CSS != want {
		t.Fatalf("CSS = %q, want %q", r.CSS, want)
	}
	if len(r.SourceMap) == 0 {
		t.Fatal("expected a non-empty source map")
	}

	// The source map must be valid JSON, version 3, and include source content.
	var m struct {
		Version        int      `json:"version"`
		Sources        []string `json:"sources"`
		SourcesContent []string `json:"sourcesContent"`
		Mappings       string   `json:"mappings"`
	}
	if err := json.Unmarshal(r.SourceMap, &m); err != nil {
		t.Fatalf("source map is not valid JSON: %v\n%s", err, r.SourceMap)
	}
	if m.Version != 3 {
		t.Fatalf("source map version = %d, want 3", m.Version)
	}
	if len(m.Sources) == 0 {
		t.Fatal("source map has no sources")
	}
	if len(m.SourcesContent) == 0 {
		t.Fatal("source map has no sourcesContent")
	}
}

func TestSourceMapError(t *testing.T) {
	_, err := CompileWithSourceMap("a { color: ")
	if err == nil {
		t.Fatal("expected an error")
	}
	var se *Error
	if !errors.As(err, &se) {
		t.Fatalf("want *sasso.Error, got %T", err)
	}
}

func TestVersions(t *testing.T) {
	if Version() == "" {
		t.Fatal("Version() is empty")
	}
	if CompilerVersion == "" {
		t.Fatal("CompilerVersion is empty")
	}
}

// TestCompilationCache verifies that UseCompilationCache wires wazero's on-disk
// compilation cache: a child process (fresh package state, so loadEngine runs
// with the cache configured) compiles once, and we assert the cache directory
// was populated. A subprocess is required because the engine is a process-global
// initialized exactly once — setting the cache after another test has already
// triggered loadEngine would be a no-op.
func TestCompilationCache(t *testing.T) {
	if dir := os.Getenv("SASSO_TEST_CACHE_DIR"); dir != "" {
		// Child: configure the cache, compile once to populate it, exit.
		UseCompilationCache(dir)
		if _, err := Compile(".a { .b { color: #336699 } }"); err != nil {
			fmt.Fprintln(os.Stderr, "child compile failed:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCompilationCache$")
	cmd.Env = append(os.Environ(), "SASSO_TEST_CACHE_DIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child process failed: %v\n%s", err, out)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatalf("compilation cache dir %s is empty — UseCompilationCache did not persist the module", dir)
	}
}

// TestConcurrent exercises the mutex-guarded single instance under load.
func TestConcurrent(t *testing.T) {
	const n = 64
	var wg sync.WaitGroup
	errs := make([]error, n)
	outs := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outs[i], errs[i] = Compile(".a { .b { color: #336699 } }")
		}(i)
	}
	wg.Wait()
	want := ".a .b {\n  color: #336699;\n}"
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if outs[i] != want {
			t.Fatalf("goroutine %d: got %q, want %q", i, outs[i], want)
		}
	}
}

func TestRepeatedCompileStableMemory(t *testing.T) {
	// Larger inputs across repeated calls exercise alloc/free + memory growth.
	var b bytes.Buffer
	for i := 0; i < 500; i++ {
		b.WriteString(".sel-")
		b.WriteString(strings.Repeat("x", 20))
		b.WriteString(" { color: #336699; margin: 0 }\n")
	}
	src := b.String()
	for i := 0; i < 50; i++ {
		out, err := Compile(src, WithStyle(Compressed))
		if err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
		if !strings.Contains(out, "#369") {
			t.Fatalf("iter %d: unexpected output head %.60s", i, out)
		}
	}
}

func BenchmarkCompile(b *testing.B) {
	src := ".a { .b { color: #336699; .c { font-size: 12px + 2px } } }"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Compile(src); err != nil {
			b.Fatal(err)
		}
	}
}
