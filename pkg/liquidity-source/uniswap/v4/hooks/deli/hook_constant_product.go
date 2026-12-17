package deli

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// ConstantProductHook is DeliHookConstantProduct: x*y=k on its own reserves. It pokes the gauges too, but a pool's
// PoolManager price never moves, so neither do they.
type ConstantProductHook struct {
	*uniswapv4.BaseHook
	Reserves     [2]*uint256.Int
	FeeTier      *uint256.Int
	isWBLTToken0 bool
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &ConstantProductHook{
		BaseHook: &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4Deli},
	}
	if pool := param.Pool; pool != nil {
		hook.Reserves = [2]*uint256.Int{big256.New(pool.Reserves[0]), big256.New(pool.Reserves[1])}
		hook.isWBLTToken0 = pool.Tokens[0].Address == wBLT
		// The hook prices with key.fee (static); Pool.SwapFee also carries the protocol fee.
		var staticExtra uniswapv4.StaticExtra
		if json.Unmarshal([]byte(pool.StaticExtra), &staticExtra) == nil {
			hook.FeeTier = uint256.NewInt(uint64(staticExtra.Fee))
		}
	}
	return hook
}, ConstantProductAddresses...)

func (h *ConstantProductHook) AllowEmptyTicks() bool {
	return true
}

func (h *ConstantProductHook) GetReserves(ctx context.Context, param *uniswapv4.HookParam) (entity.PoolReserves,
	error) {
	var reserves [2]*big.Int
	if _, err := param.RpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI:    constantProductABI,
		Target: hexutil.Encode(param.HookAddress[:]),
		Method: "getReserves",
		Params: []any{common.HexToHash(param.Pool.Address)},
	}, []any{&reserves}).Call(); err != nil {
		return nil, err
	}
	return entity.PoolReserves{reserves[0].String(), reserves[1].String()}, nil
}

func (h *ConstantProductHook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if h.Reserves[0].IsZero() || h.Reserves[1].IsZero() {
		return nil, ErrInsufficientLiquidity
	}
	if h.FeeTier.Cmp(UFeeDenom) >= 0 { // the hook takes a dynamic-fee key, then reverts on 1e6 - fee
		return nil, ErrInvalidFee
	}
	if params.CalcOut {
		amountOut, reserves, err := h.swap(params.ZeroForOne, params.AmountSpecified)
		if err != nil {
			return nil, err
		}
		return &uniswapv4.BeforeSwapResult{
			DeltaSpecified:   new(uint256.Int).Set(params.AmountSpecified),
			DeltaUnspecified: amountOut.Neg(amountOut),
			SwapInfo:         reserves,
		}, nil
	}
	amountIn, err := h.amountIn(params.ZeroForOne, params.AmountSpecified)
	if err != nil {
		return nil, err
	}
	_, reserves, err := h.swap(params.ZeroForOne, amountIn)
	if err != nil {
		return nil, err
	}
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int).Neg(params.AmountSpecified),
		DeltaUnspecified: amountIn,
		SwapInfo:         reserves,
	}, nil
}

// swap returns an exact-input swap's output and the reserves it leaves. The fee is always in wBLT and goes to the
// hook's fee processor: it is part of the input, or what the fee takes off the output.
func (h *ConstantProductHook) swap(zeroForOne bool, amountIn *uint256.Int) (*uint256.Int, [2]*uint256.Int, error) {
	in, out := 1, 0
	if zeroForOne {
		in, out = out, in
	}
	var next [2]*uint256.Int
	var feeBasis, fee uint256.Int
	amountOut, err := h.amountOut(in, amountIn, feeBasis.Sub(UFeeDenom, h.FeeTier))
	if err != nil {
		return nil, next, err
	} else if amountOut.IsZero() {
		return nil, next, ErrZeroAmountOut
	}
	next[in] = new(uint256.Int).Add(h.Reserves[in], amountIn)
	taken := amountOut
	if (in == 0) == h.isWBLTToken0 {
		next[in].Sub(next[in], big256.MulDivDown(&fee, amountIn, h.FeeTier, UFeeDenom))
	} else if taken, err = h.amountOut(in, amountIn, UFeeDenom); err != nil {
		return nil, next, err
	}
	next[out] = new(uint256.Int).Sub(h.Reserves[out], taken)
	if next[in].BitLen() > 128 {
		return nil, next, ErrOverflow
	}
	return amountOut, next, nil
}

func (h *ConstantProductHook) amountOut(in int, amountIn, feeBasis *uint256.Int) (*uint256.Int, error) {
	var amountInWithFee, numerator, denominator uint256.Int
	// With amountIn and the reserves below 2^128 only the last product can pass uint256. A larger amountIn may wrap
	// here, and is refused later: by swap on the reserve it leaves, or by the simulator's int128 check.
	amountInWithFee.Mul(amountIn, feeBasis)
	denominator.Add(denominator.Mul(h.Reserves[in], UFeeDenom), &amountInWithFee)
	if _, overflow := numerator.MulOverflow(&amountInWithFee, h.Reserves[1-in]); overflow {
		return nil, ErrOverflow
	}
	return new(uint256.Int).Div(&numerator, &denominator), nil
}

// amountIn is the smallest exact input that pays amountOut.
func (h *ConstantProductHook) amountIn(zeroForOne bool, amountOut *uint256.Int) (*uint256.Int, error) {
	reserveIn, reserveOut := h.Reserves[1], h.Reserves[0]
	if zeroForOne {
		reserveIn, reserveOut = reserveOut, reserveIn
	}
	if amountOut.Cmp(reserveOut) >= 0 {
		return nil, ErrInsufficientLiquidity
	}
	var scaled, denominator, feeBasis uint256.Int
	scaled.Mul(reserveIn, UFeeDenom)
	denominator.Mul(denominator.Sub(reserveOut, amountOut), feeBasis.Sub(UFeeDenom, h.FeeTier))
	return big256.MulDivUp(new(uint256.Int), &scaled, amountOut, &denominator), nil
}

func (h *ConstantProductHook) CloneState() uniswapv4.Hook {
	return new(*h)
}

// UpdateBalance takes the reserves the swap left. They are never written in place: quotes and clones share them.
func (h *ConstantProductHook) UpdateBalance(swapInfo any) {
	if reserves, ok := swapInfo.([2]*uint256.Int); ok {
		h.Reserves = reserves
	}
}
