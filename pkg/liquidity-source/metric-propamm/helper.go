package metricpropamm

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

// ConvertBins maps API bid/ask bins into simulator Bins.
func ConvertBins(apiBins []PairBin) []Bin {
	bins := make([]Bin, len(apiBins))
	for i, bin := range apiBins {
		bins[i] = Bin{
			BinIdx:           bin.BinIdx,
			Price:            big256.New(bin.Price),
			CumulativeVolume: big256.New(bin.CummlativeVolume),
		}
		if bin.CumulativeInput != "" {
			bins[i].CumulativeInput = big256.New(bin.CumulativeInput)
		}
	}
	return bins
}
