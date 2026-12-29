package renzo

import (
	"context"
	"errors"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type Hook struct {
	uniswapv4.Hook
	hook             string
	rate             *uint256.Int
	poolSqrtPriceX96 *uint256.Int
	minFeeBps        *uint256.Int
	maxFeeBps        *uint256.Int
}

type RenzoExtra struct {
	RateProviderAddress common.Address `json:"rP"`
	Rate                uint64         `json:"r"`
	MinFeeBps           uint64         `json:"minF"`
	MaxFeeBps           uint64         `json:"maxF"`
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &Hook{
		Hook: &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4Renzo},
		hook: param.HookAddress.Hex(),
	}

	var extra RenzoExtra
	if err := param.HookExtra.Unmarshal(&extra); err == nil {
		hook.rate = uint256.NewInt(extra.Rate)
		hook.minFeeBps = uint256.NewInt(extra.MinFeeBps)
		hook.maxFeeBps = uint256.NewInt(extra.MaxFeeBps)
	}

	if param.Pool != nil && param.Pool.Extra != "" {
		var extra uniswapv4.ExtraU256
		if err := json.Unmarshal([]byte(param.Pool.Extra), &extra); err == nil {
			if extra.ExtraTickU256 != nil && extra.SqrtPriceX96 != nil {
				hook.poolSqrtPriceX96 = extra.SqrtPriceX96
			}
		}
	}
	return hook
}, HookAddresses...)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	var extra RenzoExtra
	_ = param.HookExtra.Unmarshal(&extra)

	if extra.RateProviderAddress == valueobject.AddrZero {
		if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).AddCall(&ethrpc.Call{
			ABI:    renzoHookABI,
			Target: h.hook,
			Method: "rateProvider",
		}, []any{&extra.RateProviderAddress}).Call(); err != nil {
			return nil, err
		}
	}

	var rate, minFeeBps, maxFeeBps *uint256.Int
	if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).AddCall(&ethrpc.Call{
		ABI:    rateProviderABI,
		Target: extra.RateProviderAddress.Hex(),
		Method: "getRate",
	}, []any{&rate}).AddCall(&ethrpc.Call{
		ABI:    renzoHookABI,
		Target: h.hook,
		Method: "minFeeBps",
	}, []any{&minFeeBps}).AddCall(&ethrpc.Call{
		ABI:    renzoHookABI,
		Target: h.hook,
		Method: "maxFeeBps",
	}, []any{&maxFeeBps}).Aggregate(); err != nil {
		return nil, err
	}

	extra.Rate = rate.Uint64()
	extra.MinFeeBps = minFeeBps.Uint64()
	extra.MaxFeeBps = maxFeeBps.Uint64()
	return json.Marshal(extra)
}

func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if h.poolSqrtPriceX96 == nil || h.rate == nil || h.rate.IsZero() {
		return nil, errors.New("sqrtPriceX96 or rate is not set")
	}
	referenceSqrtPriceX96 := exchangeRateToSqrtPriceX96(h.rate)
	var fee *uint256.Int
	if params.ZeroForOne || h.poolSqrtPriceX96.Lt(referenceSqrtPriceX96) {
		fee = h.minFeeBps
	} else {
		fee = absPercentageDifferenceWad(h.poolSqrtPriceX96, referenceSqrtPriceX96)
		fee.Div(fee, B1e12)
		if fee.Lt(h.minFeeBps) {
			fee = h.minFeeBps
		} else if fee.Gt(h.maxFeeBps) {
			fee = h.maxFeeBps
		}
	}
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int),
		DeltaUnspecified: new(uint256.Int),
		SwapFee:          uniswapv4.FeeAmount(fee.Uint64()),
	}, nil
}

func exchangeRateToSqrtPriceX96(rate *uint256.Int) *uint256.Int {
	var num, den uint256.Int
	num.Sqrt(WAD).Mul(&num, q96)
	return new(uint256.Int).Div(&num, den.Sqrt(rate))
}

// The square of divX96 can pass 256 bits, so it goes through a 512-bit MulDiv.
func absPercentageDifferenceWad(sqrtPriceX96, denominatorX96 *uint256.Int) *uint256.Int {
	var divX96, scaled uint256.Int
	divX96.Mul(sqrtPriceX96, q96).Div(&divX96, denominatorX96) // sqrtPriceX96 is uint160
	res, _ := new(uint256.Int).MulDivOverflow(&divX96, scaled.Mul(&divX96, WAD), q192)
	if res.Lt(WAD) {
		return res.Sub(WAD, res)
	}
	return res.Sub(res, WAD)
}
