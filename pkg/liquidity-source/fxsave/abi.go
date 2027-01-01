package fxsave

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

//go:embed abi/FxSave.json
var abiJson []byte

// fxABI holds the fxSAVE and fxBASE (FxUSDBasePool) views.
var fxABI abi.ABI

func init() {
	var err error
	if fxABI, err = abi.JSON(bytes.NewReader(abiJson)); err != nil {
		panic(err)
	}
}
