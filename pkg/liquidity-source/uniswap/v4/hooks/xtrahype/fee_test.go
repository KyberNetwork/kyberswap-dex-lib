package xtrahype

import (
	"bufio"
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// testdata/fee_vectors.jsonl: 400 random cases of XtraHook.getCurrentFee and priceGap, computed by the deployed
// Solidity source (forge, the hook against a mock PoolManager slot0 and a mock reference): settings, pool price,
// reference answer (0 = none or reverted), direction, signed amountSpecified (negative = exact-in), and the answers.
type feeVector struct {
	BaseFee         uint32 `json:"baseFee"`
	SizeFee         uint32 `json:"sizeFee"`
	MaxFee          uint32 `json:"maxFee"`
	DriftTolerance  uint32 `json:"driftTolerance"`
	DriftMargin     uint32 `json:"driftMargin"`
	SizeThreshold0  string `json:"sizeThreshold0"`
	SizeThreshold1  string `json:"sizeThreshold1"`
	HasOracle       bool   `json:"hasOracle"`
	Probe0          string `json:"probe0"`
	SqrtPriceX96    string `json:"sqrtPriceX96"`
	RefOut          string `json:"refOut"`
	ZeroForOne      bool   `json:"zeroForOne"`
	AmountSpecified string `json:"amountSpecified"`
	Exempt          bool   `json:"exempt"`
	Gap             uint32 `json:"gap"`
	PoolAbove       bool   `json:"poolAbove"`
	Fee             uint32 `json:"fee"`
}

func bi(t *testing.T, s string) *big.Int {
	t.Helper()
	v, ok := new(big.Int).SetString(s, 10)
	require.True(t, ok, s)
	return v
}

func TestFee_MatchesSolidityVectors(t *testing.T) {
	t.Parallel()
	f, err := os.Open("testdata/fee_vectors.jsonl")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	var n, drift int
	for sc := bufio.NewScanner(f); sc.Scan(); {
		var v feeVector
		require.NoError(t, json.Unmarshal(sc.Bytes(), &v))
		if v.Exempt {
			continue // fee-exempt accounts (the XLP vault) are not aggregator executors
		}
		c := Config{BaseFee: v.BaseFee, SizeFee: v.SizeFee, MaxFee: v.MaxFee, DriftTolerance: v.DriftTolerance,
			DriftMargin: v.DriftMargin, SizeThreshold0: uint256.MustFromBig(bi(t, v.SizeThreshold0)),
			SizeThreshold1: uint256.MustFromBig(bi(t, v.SizeThreshold1)), HasOracle: v.HasOracle,
			Probe0: uint256.MustFromBig(bi(t, v.Probe0))}
		sqrtP, refOut, spec := bi(t, v.SqrtPriceX96), bi(t, v.RefOut), bi(t, v.AmountSpecified)
		exactIn := spec.Sign() < 0
		amount := new(big.Int).Abs(spec)
		if v.HasOracle {
			gap, above := priceGap(c.Probe0.ToBig(), sqrtP, refOut)
			require.Equal(t, v.Gap, gap, "line %d", n+1)
			if gap != noReference {
				require.Equal(t, v.PoolAbove, above, "line %d", n+1)
			}
		}
		fee := c.currentFee(v.ZeroForOne, amount, exactIn == v.ZeroForOne, sqrtP, refOut)
		require.Equal(t, v.Fee, fee, "line %d: %+v", n+1, v)
		if fee != v.BaseFee && fee != v.SizeFee && fee != v.MaxFee {
			drift++
		}
		n++
	}
	require.Greater(t, n, 350)
	require.Greater(t, drift, 50, "the vectors exercise the drift fee")
}
