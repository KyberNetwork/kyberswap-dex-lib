// Package cases reads the unit vectors the vendored math's tests replay: each file is one function of the deployed
// pair implementation called on chosen inputs, with what the deployed code answered (its outputs, or its revert's
// name, selector and data).
package cases

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// Dir is the directory holding the unit vectors, under one directory per pair implementation.
func Dir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("cases: no caller information")
	}
	return filepath.Join(filepath.Dir(file), "testdata")
}

// UnitFile is one function's vectors.
type UnitFile struct {
	Function string       `json:"function"`
	Vectors  []UnitVector `json:"vectors"`
}

// UnitVector is one call: its inputs by Solidity parameter name, and its outputs by return name or its revert.
type UnitVector struct {
	In     map[string]json.RawMessage `json:"in"`
	Out    map[string]json.RawMessage `json:"out,omitempty"`
	Revert *Revert                    `json:"revert,omitempty"`
	Note   string                     `json:"note,omitempty"`
}

// Revert is a revert's error name, 4-byte selector and full data, lowercase 0x-hex.
type Revert struct {
	Name     string `json:"name"`
	Selector string `json:"selector"`
	Data     string `json:"data"`
}

// LoadUnit reads one unit vector file. It refuses an unknown key, a file without vectors and a vector with both or
// neither of outputs and a revert.
func LoadUnit(path string) (*UnitFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f UnitFile
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("cases: %s: %w", path, err)
	}
	if len(f.Vectors) == 0 {
		return nil, fmt.Errorf("cases: %s: no vector", path)
	}
	for i, v := range f.Vectors {
		if (v.Out == nil) == (v.Revert == nil) {
			return nil, fmt.Errorf("cases: %s: vector %d: %w", path, i, errors.New("outputs or a revert, exactly one"))
		}
	}
	return &f, nil
}
