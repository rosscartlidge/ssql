package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSelfReadIsCorrected: the visitor's low-pass answer (2026-12-08) tees
// the signal to original.jsonl and reads it back with union in the same
// pipeline. Its "no such file" was taken for a file the question imagined,
// so it went out as an illustration, uncorrected. Now it goes back to the
// model with why, and the corrected pipeline (a join of the filtered signal
// to the original) is the verified answer (DFC169 §12.35).
func TestSelfReadIsCorrected(t *testing.T) {
	bad := "```bash\nssql from signal.csv | ssql tee original.jsonl | ssql fft -field amplitude -rate 100 -phase | ssql update -set-expr magnitude 'frequency > 10 ? 0.0 : magnitude' | ssql ifft -magnitude magnitude -phase phase | ssql union -file original.jsonl | ssql to csv\n```\n"
	good := "```bash\nssql from signal.csv | ssql window -row-number n | ssql update -set-expr index 'n - 1' | ssql join <(ssql from signal.csv | ssql fft -field amplitude -rate 100 -phase | ssql update -set-expr magnitude 'frequency > 10 ? 0.0 : magnitude' | ssql ifft -magnitude magnitude -phase phase) -using index | ssql to csv\n```\n"
	s, logPath := testServer(t, bad, good, "OK")
	w, resp := post(t, s.handler(), askRequest{Question: "Can you do a low pass filter and show the original and filtered signal on the same chart"})
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if resp.Status != "verified" || !strings.Contains(resp.Pipeline, "join <(") || !strings.HasPrefix(resp.Output, "t,amplitude,n,index,signal\n") {
		t.Errorf("status %s, pipeline %s, output %.80q", resp.Status, resp.Pipeline, resp.Output)
	}
	if !strings.Contains(fmt.Sprint(lastCall), "original.jsonl is named by more than one stage") {
		t.Errorf("the correction did not say why")
	}
	var l logLine
	b, _ := os.ReadFile(logPath)
	json.Unmarshal(bytes.TrimSpace(b), &l)
	if len(l.Attempts) != 1 || !strings.Contains(l.Attempts[0].Pipeline, "tee original.jsonl") {
		t.Errorf("the log's attempts: %+v", l.Attempts)
	}
}

// TestImaginedFileIsAnIllustration: a file the question imagined, named
// once, still cannot be corrected into existence.
func TestImaginedFileIsAnIllustration(t *testing.T) {
	s, _ := testServer(t, "```bash\nssql from sales.tsv | ssql group-by region -sum amount total | ssql to table\n```\n")
	_, resp := post(t, s.handler(), askRequest{Question: "total amount per region in my sales.tsv"})
	if resp.Status != "illustration" {
		t.Errorf("status %s, want illustration", resp.Status)
	}
}

// TestSelfRead: a file the run wrote that another stage names is read by
// the pipeline that writes it; a file only its writer names is an output.
// The run reports what it wrote, which is how selfRead knows.
func TestSelfRead(t *testing.T) {
	const loop = "ssql from a.csv | ssql tee x.jsonl | ssql union -file x.jsonl | ssql to csv"
	if selfRead(loop, []string{"x.jsonl"}) == "" {
		t.Errorf("tee then union of its file passed")
	}
	if selfRead("ssql from a.csv | ssql join <(ssql from x.jsonl) -using k | ssql tee x.jsonl", []string{"x.jsonl"}) == "" {
		t.Errorf("a file read inside <(…) and written by tee passed")
	}
	if p := selfRead("ssql from a.csv | ssql tee x.jsonl | ssql to csv out.csv", []string{"x.jsonl", "out.csv"}); p != "" {
		t.Errorf("two outputs refused: %s", p)
	}
	if got := missingFile("Error: opening x.jsonl: open x.jsonl: no such file or directory"); got != "x.jsonl" {
		t.Errorf("missingFile: %q", got)
	}

	data := t.TempDir()
	os.WriteFile(filepath.Join(data, "a.csv"), []byte("k\n1\n"), 0o644)
	box := sandbox{ssql: ssqlForTest(t), dataDir: data, timeout: 20 * time.Second, jail: jailAvailable() == ""}
	r := box.run("ssql from a.csv | ssql tee x.jsonl | ssql to csv out.csv")
	if r.err != nil || strings.Join(r.created, " ") != "out.csv x.jsonl" {
		t.Errorf("created %v (err %v %s), want out.csv and x.jsonl", r.created, r.err, r.stderr)
	}
}
