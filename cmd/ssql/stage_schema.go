package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"

	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// stageSchema is a record-mode stage's output header, asked of the stage
// itself: the same command line run again, in this process, in schema mode
// (SSQL_MODE=schema), reading its upstream's header. The command stays the
// one authority on its columns (DFC115, DFC170); a sink names them when a
// result has no rows (TODO triage 2026-12-19, item 3). In-process because a
// second process per stage cost ~13 ms of start each, serially along the
// pipe, where the schema work is ~1 ms (measured 2026-12-19).
//
// nil is unknown, which loses nothing: the upstream's header is unknown, the
// stage refuses or panics in schema mode, or it writes no header (a pivot).
func stageSchema(upstream *lib.CodeFragment, readUpstream bool) (schema json.RawMessage) {
	var input []byte
	if readUpstream {
		if upstream == nil || upstream.OutputSchema == nil {
			return nil
		}
		input = append(append([]byte(`{"_schema":`), upstream.OutputSchema...), "}\n"...)
	}

	restore, err := redirectForSchema(input)
	if err != nil {
		return nil
	}
	ok := func() (ok bool) {
		defer func() {
			if recover() != nil {
				ok = false
			}
		}()
		return buildRootCommand().Execute(lib.StripGenerateFlag(os.Args[1:])) == nil
	}()
	text := restore()
	if !ok {
		return nil
	}
	return schemaObject(text)
}

// redirectForSchema points the process at schema mode for one run: env,
// stdin (the upstream header), stdout (captured) and stderr (discarded, a
// refusal here only means unknown). restore puts everything back and
// returns what was written; calling it twice is harmless.
func redirectForSchema(input []byte) (restore func() []byte, err error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}
	go func() {
		inW.Write(input)
		inW.Close()
	}()
	out := &bytes.Buffer{}
	done := make(chan struct{})
	go func() {
		io.Copy(out, outR)
		close(done)
	}()

	savedIn, savedOut, savedErr := os.Stdin, os.Stdout, os.Stderr
	mode, hadMode := os.LookupEnv("SSQL_MODE")
	legacy, hadLegacy := os.LookupEnv("SSQLGO")
	os.Stdin, os.Stdout, os.Stderr = inR, outW, devnull
	os.Setenv("SSQL_MODE", "schema")
	os.Unsetenv("SSQLGO")

	restored := false
	return func() []byte {
		if restored {
			return out.Bytes()
		}
		restored = true
		os.Stdin, os.Stdout, os.Stderr = savedIn, savedOut, savedErr
		setOrUnset("SSQL_MODE", mode, hadMode)
		setOrUnset("SSQLGO", legacy, hadLegacy)
		outW.Close()
		<-done
		inR.Close()
		outR.Close()
		devnull.Close()
		return out.Bytes()
	}, nil
}

func setOrUnset(key, val string, had bool) {
	if had {
		os.Setenv(key, val)
	} else {
		os.Unsetenv(key)
	}
}

// schemaObject is the object of a schema-mode output's `_schema` line, nil
// when the first line is not one.
func schemaObject(text []byte) json.RawMessage {
	line, _, _ := bufio.NewReader(bytes.NewReader(text)).ReadLine()
	var m map[string]json.RawMessage
	if json.Unmarshal(line, &m) != nil || m["_schema"] == nil {
		return nil
	}
	return m["_schema"]
}
