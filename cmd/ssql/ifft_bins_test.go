package main

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestIFFTPlacesBinsByIndex: `fft | where -if frequency ge 10 | ifft` is
// a high-pass filter. ifft read its rows as bins 0, 1, 2… whatever their
// index, so the bins after the dropped ones moved down: a 20 Hz tone came
// back at about 12 Hz, and the signal was shorter. The FAQ answered a
// visitor's "how do I apply a high-pass filter?" with it, verified, as
// cli-signal-processing.md showed it (DFC169 §12.34). Each row now goes to
// its index (ssql.SpectrumBins), in exec and in generated Go.
//
// The oracle is independent: 2 Hz + 20 Hz sampled at 128 Hz for 256
// samples puts both tones on exact bins (0.5 Hz apart), so the high-pass
// must give back sin(2π·20t), sample for sample.
func TestIFFTPlacesBinsByIndex(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("t,amplitude\n")
	for i := range 256 {
		tt := float64(i) / 128
		fmt.Fprintf(&b, "%g,%.17g\n", tt, math.Sin(2*math.Pi*2*tt)+math.Sin(2*math.Pi*20*tt))
	}
	if err := os.WriteFile(filepath.Join(dir, "two.csv"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	pipe := bin + " from two.csv | " + bin + " fft -field amplitude -rate 128 -phase | " +
		bin + " where -if frequency ge 10 | " + bin + " ifft -magnitude magnitude -phase phase | " + bin + " to csv"
	check := func(lane, out string) {
		t.Helper()
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 257 || lines[0] != "index,signal" {
			t.Errorf("%s: %d lines (want a header and 256 samples), first %q", lane, len(lines), lines[0])
			return
		}
		for i, line := range lines[1:] {
			_, v, _ := strings.Cut(line, ",")
			got, err := strconv.ParseFloat(v, 64)
			want := math.Sin(2 * math.Pi * 20 * float64(i) / 128)
			if err != nil || math.Abs(got-want) > 1e-9 {
				t.Errorf("%s: sample %d is %s, want %.6f (the 20 Hz tone alone)", lane, i, v, want)
				return
			}
		}
	}
	cmd := exec.Command("bash", "-c", "set -o pipefail; "+pipe)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("exec: %v\n%s", err, out)
	}
	check("exec", string(out))
	for _, mode := range []string{"record", "typed"} {
		out, err := runGeneratedPipeline(t, bin, dir, mode, pipe)
		if err != nil {
			t.Fatalf("%s: %v\n%s", mode, err, out)
		}
		check(mode, out)
	}

	// A spectrum with an index twice is refused, not summed or reordered.
	if err := os.WriteFile(filepath.Join(dir, "dup.csv"), []byte("index,magnitude,phase\n0,1,0\n1,2,0\n1,3,0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dup := exec.Command("bash", "-c", "set -o pipefail; "+bin+" from dup.csv | "+bin+" ifft -magnitude magnitude -phase phase")
	dup.Dir = dir
	if out, err := dup.CombinedOutput(); err == nil || !strings.Contains(string(out), "index 1 appears twice") {
		t.Errorf("a repeated index: err=%v\n%s", err, out)
	}
}
