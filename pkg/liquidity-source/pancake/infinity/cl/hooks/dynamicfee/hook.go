// Package dynamicfee ports PancakeSwap Infinity's CLDynamicFeeHook (0x32C59D55, verified on Sourcify for
// bsc and base): beforeSwap raises the LP fee when the swap moves the price away from the hook's ewVWAP.
package dynamicfee

import (
	"context"
	"errors"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl"
	velomath "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velocore-v2/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = cl.RegisterHooksFactory(func(param *cl.HookParam) cl.Hook {
	h := &Hook{Hook: cl.NewBaseHook(valueobject.ExchangePancakeInfinityCLDynamic, param)}
	if len(param.HookExtra) > 0 {
		var extra Extra
		if json.Unmarshal(param.HookExtra, &extra) == nil {
			h.extra = &extra
		}
	}
	return h
},
	common.HexToAddress("0x32C59D556B16DB81DFc32525eFb3CB257f7e493d"),
)

var (
	ErrNotTracked  = errors.New("dynamic fee state not tracked")
	ErrSwappedOnce = errors.New("dynamic fee pool already swapped in this route")

	pricePrecision = uint256.MustFromDecimal("18448130884583730000")
	feeUnit        = uint256.NewInt(1_000_000)
	pifMax         = uint256.NewInt(200_000)
	wad            = uint256.NewInt(1e18)
	wadSquared     = new(uint256.Int).Mul(wad, wad)
	log2E          = uint256.NewInt(1_442695040888963407)
	expMaxInput    = uint256.MustFromDecimal("133084258667509499440")
)

// Extra is the hook's state for one pool.
type Extra struct {
	Emergency           bool         `json:"e,omitempty"`
	DFFMax              uint64       `json:"m"`
	BaseLpFee           uint64       `json:"b"`
	WeightedVolume      *uint256.Int `json:"v"`
	WeightedPriceVolume *uint256.Int `json:"pv"`
	EwVWAPX             *uint256.Int `json:"w"`
}

type Hook struct {
	cl.Hook
	extra *Extra
	// swapped: afterSwap moved the ewVWAP, and legs a router merges pay the fee of their total input, so
	// no second swap is quoted.
	swapped bool
}

var _ cl.HookWithImpactFee = (*Hook)(nil)

func (h *Hook) Track(ctx context.Context, param *cl.HookParam) ([]byte, error) {
	var emergency bool
	var config struct{ Alpha, DffMax, BaseLpFee *big.Int }
	var state struct{ WeightedVolume, WeightedPriceVolume, EwVWAPX *big.Int }
	target, poolId := hexutil.Encode(param.HookAddress[:]), common.HexToHash(param.Pool.Address)
	if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).AddCall(&ethrpc.Call{
		ABI: hookABI, Target: target, Method: "emergencyFlag",
	}, []any{&emergency}).AddCall(&ethrpc.Call{
		ABI: hookABI, Target: target, Method: "poolConfigs", Params: []any{poolId},
	}, []any{&config}).AddCall(&ethrpc.Call{
		ABI: hookABI, Target: target, Method: "poolEWVWAPParams", Params: []any{poolId},
	}, []any{&state}).Aggregate(); err != nil {
		return nil, err
	}
	return json.Marshal(Extra{
		Emergency: emergency, DFFMax: config.DffMax.Uint64(), BaseLpFee: config.BaseLpFee.Uint64(),
		WeightedVolume:      uint256.MustFromBig(state.WeightedVolume),
		WeightedPriceVolume: uint256.MustFromBig(state.WeightedPriceVolume),
		EwVWAPX:             uint256.MustFromBig(state.EwVWAPX),
	})
}

// ImpactFee is beforeSwap's LP fee override, 0 for none.
func (h *Hook) ImpactFee(zeroForOne bool, sqrtBefore, sqrtAfter *uint256.Int) (cl.FeeAmount, error) {
	e := h.extra
	if e == nil || e.WeightedVolume == nil || e.WeightedPriceVolume == nil || e.EwVWAPX == nil {
		return 0, ErrNotTracked
	} else if e.Emergency {
		return 0, nil
	} else if h.swapped {
		return 0, ErrSwappedOnce
	} else if e.WeightedVolume.IsZero() && e.WeightedPriceVolume.IsZero() && e.EwVWAPX.IsZero() {
		return 0, nil // first swap
	}

	var priceBefore uint256.Int
	big256.MulDivDown(&priceBefore, sqrtBefore, sqrtBefore, pricePrecision)
	if zeroForOne && !e.EwVWAPX.Gt(&priceBefore) || !zeroForOne && !e.EwVWAPX.Lt(&priceBefore) {
		return 0, nil
	}
	return dynamicFee(sqrtBefore, sqrtAfter, e.BaseLpFee, e.DFFMax), nil
}

// dynamicFee is _calculateDynamicFee, with PRB-math's exp and inv inlined.
func dynamicFee(sqrtBefore, sqrtAfter *uint256.Int, baseLpFee, dffMax uint64) cl.FeeAmount {
	var pif, tmp, diff uint256.Int
	dff := dffMax
	if tmp.Div(sqrtAfter, sqrtBefore).CmpUint64(12) >= 0 {
		pif.Set(pifMax)
	} else {
		big256.MulDivDown(&pif, tmp.Add(sqrtAfter, sqrtBefore), feeUnit, sqrtBefore)
		if sqrtAfter.Gt(sqrtBefore) {
			diff.Sub(sqrtAfter, sqrtBefore)
		} else {
			diff.Sub(sqrtBefore, sqrtAfter)
		}
		big256.MulDivDown(&pif, &pif, &diff, sqrtBefore)
		if pif.CmpUint64(baseLpFee) <= 0 {
			return 0
		}

		var exponent uint256.Int
		big256.MulDivDown(&exponent, tmp.SubUint64(&pif, baseLpFee), wad, diff.SetUint64(baseLpFee))
		if !exponent.Gt(expMaxInput) {
			// exp(x) = exp2(x*log2(e)), taking a 64.64 input
			exponent.Div(exponent.Mul(&exponent, log2E), wad)
			exponent.Div(exponent.Lsh(&exponent, 64), wad)
			var inter uint256.Int
			inter.Div(wadSquared, velomath.Common.Exp2(&exponent)) // e^-x, below 1e18 as x > 0
			tmp.Mul(tmp.SetUint64(dffMax), inter.Sub(wad, &inter))
			dff = tmp.Div(&tmp, wad).Uint64()
		}
		if pif.Gt(pifMax) {
			pif.Set(pifMax)
		}
	}
	if fee := dff * pif.Uint64() / 1_000_000; fee >= baseLpFee {
		return cl.FeeAmount(fee)
	}
	return 0
}

func (h *Hook) CloneState() cl.Hook {
	cloned := *h
	return &cloned
}

func (h *Hook) UpdateBalance(any) { h.swapped = true }
