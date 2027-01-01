package fxsave

type Config struct {
	DexId string `json:"dexId"`
	// FxSave is the SavingFxUSD vault; fxBASE, fxUSD and USDC are read from it.
	FxSave string `json:"fxSave"`
}
