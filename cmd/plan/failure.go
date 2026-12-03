package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/pgplex/pgschema/internal/model"
)

// This file is patch 9 of the merp fork (see fork/README.md and
// internal/model/failure.go, merp#2374): a plan whose desired state cannot be
// materialized writes the object that failed where --output-json would have
// written the plan, so the caller that reads the plan there reads the failure
// as fields. The error itself still ends the command: the human line on
// stderr and the exit code are upstream's.

// failureDocument is the JSON a failed plan writes: one "failure" object,
// never a plan's fields, so a reader tells the two apart by its key.
type failureDocument struct {
	Failure materializeFailure `json:"failure"`
}

// materializeFailure is a model.ObjectFailure with the stage that failed.
type materializeFailure struct {
	Stage string `json:"stage"`
	*model.ObjectFailure
}

// writeFailure writes err to the --output-json target when it is an object
// of the desired state failing to materialize; any other error, or a plan
// without --output-json, writes nothing. A write that fails is said on
// stderr, beside the plan's own error.
func writeFailure(err error) {
	var failure *model.ObjectFailure
	if outputJSON == "" || !errors.As(err, &failure) {
		return
	}
	data, marshalErr := json.MarshalIndent(failureDocument{Failure: materializeFailure{Stage: "materialize", ObjectFailure: failure}}, "", "  ")
	if marshalErr != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to generate JSON failure output: %v\n", marshalErr)
		return
	}
	data = append(data, '\n')
	if outputJSON == "stdout" {
		fmt.Print(string(data))
		return
	}
	if writeErr := os.WriteFile(outputJSON, data, 0644); writeErr != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to write json failure output to %s: %v\n", outputJSON, writeErr)
	}
}
