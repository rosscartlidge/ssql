package commands

import (
	"fmt"
	"iter"
	"slices"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// RegisterIFFT registers the ifft subcommand
func RegisterIFFT(cmd *cf.CommandBuilder) *cf.CommandBuilder {
	cmd.Subcommand("ifft").
		Description("Compute Inverse Fast Fourier Transform to reconstruct time-domain signal. Each row is a bin, placed at its index field (fft writes it), so bins a where dropped are zero: a high-pass or notch filter. Dropping the highest bins (a low-pass, a band-pass) shortens the signal instead; set their magnitude to 0 with update").
		Example("ssql from spectrum.csv | ssql ifft -magnitude mag -phase phase", "Reconstruct signal from magnitude and phase").
		Example("ssql ifft -file spectrum.arrow -magnitude mag -phase phase", "Direct Arrow read (fastest)").
		Example("ssql from signal.csv | ssql fft -field value -rate 100 -phase | ssql where -if frequency ge 10 | ssql ifft -magnitude magnitude -phase phase", "High-pass filter: drop the bins under 10 Hz").
		Flag("-file").
		String().
		Global().
		Completer(&cf.FileCompleter{Pattern: "*.{arrow,csv,json,jsonl}"}).
		Help("Input file (Arrow files use optimized direct signal extraction)").
		Done().
		Flag("-magnitude", "-m").
		String().
		Global().
		Required().
		FieldsFromFlag("-file").
		Help("Field containing magnitude values").
		Done().
		Flag("-phase", "-p").
		String().
		Global().
		Required().
		FieldsFromFlag("-file").
		Help("Field containing phase values (in radians)").
		Done().
		Flag("-output", "-o").
		String().
		Default("signal").
		Global().
		Help("Output field name for reconstructed signal (default: signal)").
		Done().
		Flag("-generate", "-g").
		Bool().
		Global().
		Help("Generate Go code instead of executing").
		Done().
		Handler(func(ctx *cf.Context) error {
			var inputFile string
			var magnitudeField string
			var phaseField string
			var outputField string = "signal"
			var generate bool

			if val, ok := ctx.GlobalFlags["-file"]; ok {
				inputFile = val.(string)
			}
			if val, ok := ctx.GlobalFlags["-magnitude"]; ok {
				magnitudeField = val.(string)
			}
			if val, ok := ctx.GlobalFlags["-phase"]; ok {
				phaseField = val.(string)
			}
			if val, ok := ctx.GlobalFlags["-output"]; ok {
				outputField = val.(string)
			}
			if val, ok := ctx.GlobalFlags["-generate"]; ok {
				generate = val.(bool)
			}

			if magnitudeField == "" {
				return fmt.Errorf("-magnitude is required")
			}
			if phaseField == "" {
				return fmt.Errorf("-phase is required")
			}

			if shouldGenerate(generate) {
				return generateIFFTCode(inputFile, magnitudeField, phaseField, outputField)
			}

			// Extract magnitude and phase based on input source
			var magnitude, phase []float64
			var err error

			if inputFile != "" && strings.HasSuffix(strings.ToLower(inputFile), ".arrow") {
				// Optimized path: direct Arrow signal extraction
				magnitude, err = extractSignalFromArrow(inputFile, magnitudeField)
				if err != nil {
					return fmt.Errorf("extracting magnitude from Arrow: %w", err)
				}
				phase, err = extractSignalFromArrow(inputFile, phaseField)
				if err != nil {
					return fmt.Errorf("extracting phase from Arrow: %w", err)
				}
			} else if inputFile != "" {
				// Read from other file formats via Records
				records, rerr := readRecordsFile(inputFile)
				if rerr != nil {
					return rerr
				}
				if magnitude, phase, err = ssql.SpectrumBins(records, magnitudeField, phaseField); err != nil {
					return err
				}
			} else {
				// Read from stdin (pipeline mode)
				schemaAndRecords := lib.ReadJSONLWithSchema(ctx.Stdin())
				// An unknown field read as a signal of zeros: a confident,
				// meaningless result, exit 0 (fft fixed it in the DFC133
				// sweep; found here by TestSchemaModeRejectsUnknownFields,
				// DFC170).
				if err := validateFieldsSchema(schemaAndRecords.Schema, []string{magnitudeField, phaseField}, "ifft"); err != nil {
					return err
				}
				// Each row goes to its bin by index, so a where that
				// dropped bins zeroes them (ssql.SpectrumBins, the one
				// reader generated code uses too).
				records := slices.Collect(schemaAndRecords.Records)
				if magnitude, phase, err = ssql.SpectrumBins(records, magnitudeField, phaseField); err != nil {
					return err
				}
			}

			if schemaMode() && len(magnitude) == 0 {
				magnitude, phase = schemaModeSignal(nil), schemaModeSignal(nil)
			}
			if len(magnitude) == 0 {
				return fmt.Errorf("no data found in fields %q and %q", magnitudeField, phaseField)
			}

			// Compute inverse FFT
			signal, err := ssql.IFFT(magnitude, phase)
			if err != nil {
				return fmt.Errorf("computing IFFT: %w", err)
			}

			// Convert signal to records
			signalRecords := signalToRecords(signal, outputField)

			// Write output as JSONL
			if err := writeWithInferredSchema(signalRecords, writeWithInferredSchemaOptions{w: ctx.Stdout()}); err != nil {
				return fmt.Errorf("writing output: %w", err)
			}

			return nil
		}).
		Done()
	return cmd
}

// signalToRecords converts a signal to a sequence of records with index and value fields.
func signalToRecords(signal ssql.Signal, outputField string) iter.Seq[ssql.Record] {
	return func(yield func(ssql.Record) bool) {
		for i, v := range signal {
			mut := ssql.MakeMutableRecord()
			mut = mut.Int("index", int64(i))
			mut = mut.Float(outputField, v)
			if !yield(mut.Freeze()) {
				return
			}
		}
	}
}

// generateIFFTCode generates Go code for the ifft command
func generateIFFTCode(inputFile, magnitudeField, phaseField, outputField string) error {
	fragments, err := lib.ReadAllCodeFragments()
	if err != nil {
		return fmt.Errorf("reading code fragments: %w", err)
	}
	for _, frag := range fragments {
		if err := lib.WriteCodeFragment(frag); err != nil {
			return fmt.Errorf("writing previous fragment: %w", err)
		}
	}

	// If reading directly from Arrow file, generate optimized code
	if inputFile != "" && strings.HasSuffix(strings.ToLower(inputFile), ".arrow") {
		code := fmt.Sprintf(`magnitude, err := arrow.ExtractSignal(%q, %q)
	if err != nil {
		return fmt.Errorf("Error extracting magnitude: %%w", err)
	}
	phase, err := arrow.ExtractSignal(%q, %q)
	if err != nil {
		return fmt.Errorf("Error extracting phase: %%w", err)
	}

	signal, err := ssql.IFFT(magnitude, phase)
	if err != nil {
		return fmt.Errorf("Error computing IFFT: %%w", err)
	}

	ifftRecords := signalToRecordsFunc(signal, %q)`,
			inputFile, magnitudeField,
			inputFile, phaseField,
			outputField)

		frag := lib.NewInitFragment("ifftRecords", code, []string{"os", arrowImport}, getCommandString())
		return lib.WriteCodeFragment(frag)
	}

	// Standard pipeline mode
	var inputVar string
	if len(fragments) > 0 {
		inputVar = fragments[len(fragments)-1].Var
	} else {
		inputVar = "records"
	}

	outputVar := "ifftRecords"

	// Use the IFFTFilter function that works with the code generation system
	// A missing field is refused at run time, as exec refuses it (DFC170).
	filter := fmt.Sprintf(`ssql.IFFTFilter(%q, %q, %q)`, magnitudeField, phaseField, outputField)
	code := fmt.Sprintf("%s := %s(%s)", outputVar, checkedFilter(fragments, "ifft", []string{magnitudeField, phaseField}, filter), inputVar)

	frag := lib.NewStmtFragment(outputVar, inputVar, code, nil, getCommandString())
	return lib.WriteCodeFragment(frag)
}
