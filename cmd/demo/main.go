// Command demo is a tiny consumer of the sasso-go package: it compiles an SCSS
// snippet, prints the CSS, and (when a dart-sass binary is available) benchmarks
// in-process compilation against spawning dart-sass once per compile.
package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"time"

	sasso "github.com/momiji-rs/sasso-go"
)

const sample = `$brand: #336699;

.card {
  color: $brand;
  .title {
    font-size: 12px + 2px;
    &:hover { color: lighten($brand, 10%); }
  }
}`

func main() {
	fmt.Printf("sasso-go %s (bundled sasso core %s)\n\n", sasso.Version(), sasso.CompilerVersion)

	// Cold start: the very first Compile pays the one-time wazero module
	// compilation + instantiation cost. Measure it before anything else.
	cold := time.Now()
	css, err := sasso.Compile(sample)
	coldDur := time.Since(cold)
	if err != nil {
		fmt.Fprintln(os.Stderr, "compile error:", err)
		os.Exit(1)
	}
	fmt.Println("--- expanded ---")
	fmt.Print(css)

	// Compressed.
	min, err := sasso.Compile(sample, sasso.WithStyle(sasso.Compressed))
	if err != nil {
		fmt.Fprintln(os.Stderr, "compile error:", err)
		os.Exit(1)
	}
	fmt.Println("\n--- compressed ---")
	fmt.Println(min)

	// A Sass error becomes a *sasso.Error.
	if _, err := sasso.Compile(".a { color: $undefined; }"); err != nil {
		fmt.Printf("\n--- error demo ---\n%v (type %T)\n", err, err)
	}

	benchmark(coldDur)
}

// benchmark compares in-process Compile to spawning a fresh dart-sass per call.
// coldDur is the one-time cost (wazero module compilation + instantiation +
// first Sass compile) measured by the caller.
func benchmark(coldDur time.Duration) {
	const iters = 50
	src := sample

	// The engine is already warm here (main compiled once above), so the loop
	// measures steady-state throughput.
	start := time.Now()
	for i := 0; i < iters; i++ {
		if _, err := sasso.Compile(src); err != nil {
			fmt.Fprintln(os.Stderr, "bench error:", err)
			return
		}
	}
	sassoPer := time.Since(start) / iters

	fmt.Printf("\n--- benchmark (%d iterations) ---\n", iters)
	fmt.Printf("sasso-go cold start (wasm compile+instantiate+1st compile): %v\n", coldDur)
	fmt.Printf("sasso-go warm in-process Compile:    %v/op\n", sassoPer)

	// Compare against spawning dart-sass per compile, if present.
	dart := findDart()
	if dart == "" {
		fmt.Println("dart-sass not found; skipping spawn comparison")
		return
	}
	start = time.Now()
	for i := 0; i < iters; i++ {
		cmd := exec.Command(dart, "--stdin", "--no-source-map")
		cmd.Stdin = bytes.NewReader([]byte(src))
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "dart spawn error:", err)
			return
		}
	}
	dartPer := time.Since(start) / iters

	fmt.Printf("dart-sass spawn-per-compile:         %v/op\n", dartPer)
	if sassoPer > 0 {
		fmt.Printf("speedup (in-process vs dart spawn):  %.1fx\n",
			float64(dartPer)/float64(sassoPer))
	}
}

func findDart() string {
	for _, c := range []string{"/tmp/dart-sass/sass", "sass"} {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}
