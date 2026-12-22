package hermes

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

// Hook quotes a Hermes sister pool. The hook returns no delta and no fee, but beforeSwap first
// arbitrages the sister against its main pool. Where that trades the same way as the user, it takes
// the better price before the user's swap runs, so the simulator swaps the capture and the user
// together and takes the capture's amounts off. A capture in the user's favour is not modelled.
type Hook struct {
	uniswapv4.BaseHook `json:"-"`

	QuoteIs0    bool      `json:"q0"`
	Main        poolState `json:"m"`
	Sister      poolState `json:"s"`
	ProtocolFee uint32    `json:"pf"` // sister slot0.protocolFee

	// Bounds are the initialized ticks around the sister's price; Sister.Liq holds between them.
	Lower, Upper uint256.Int `json:"-"`
	Tracked      bool        `json:"-"`
	Stale        bool        `json:"-"`
	// Used is set once a route has swapped here: the afterSwap capture then moves the sister price only
	// if it is profitable, which depends on what the main pool's own hook takes.
	Used bool `json:"-"`
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: exchange}}
	hook.Tracked = param.HookExtra.Unmarshal(hook) == nil && !hook.Sister.SqrtP.IsZero()
	hook.Stale = param.StaleCheck && time.Now().Unix()-param.TrackedAt > maxAgeSecs
	if param.Pool != nil {
		hook.Lower, hook.Upper = tickBounds(param.Pool.Extra)
	}
	return hook
}, HookAddresses...)

// tickBounds returns the sqrt prices of the initialized ticks around the pool's current tick.
func tickBounds(extraJSON string) (lower, upper uint256.Int) {
	var extra uniswapv4.ExtraU256
	if json.Unmarshal([]byte(extraJSON), &extra) != nil || extra.ExtraTickU256 == nil || extra.Tick == nil {
		return
	}
	lo, hi := v3Utils.MinTick, v3Utils.MaxTick
	for _, t := range extra.Ticks {
		if t.Index <= *extra.Tick {
			lo = max(lo, t.Index)
		} else {
			hi = min(hi, t.Index)
		}
	}
	_ = v3Utils.GetSqrtRatioAtTickV2(lo, &lower)
	_ = v3Utils.GetSqrtRatioAtTickV2(hi, &upper)
	return
}

type poolKey struct {
	Currency0   common.Address
	Currency1   common.Address
	Fee         *big.Int
	TickSpacing *big.Int
	Hooks       common.Address
}

type sisterRPC struct {
	Main     poolKey
	QuoteIs0 bool
	Set      bool
}

// Track reads the sister's registration, then both pools' slot0 and liquidity from PoolManager
// storage at the same block.
func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	pm, err := poolManager(param)
	if err != nil {
		return nil, err
	}
	sisterID := common.HexToHash(param.Pool.Address)
	var sister sisterRPC
	if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
		SetOverrides(param.Overrides).AddCall(&ethrpc.Call{ABI: hermesABI,
		Target: hexutil.Encode(param.HookAddress[:]), Method: "sisters", Params: []any{sisterID}},
		[]any{&sister}).Aggregate(); err != nil {
		return nil, fmt.Errorf("failed to read hermes sister: %w", err)
	} else if !sister.Set {
		return nil, ErrNotTracked
	}

	var words [4][32]byte // sister slot0, liquidity; main slot0, liquidity
	req := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).SetOverrides(param.Overrides)
	for i, id := range [2]common.Hash{sisterID, mainID(&sister.Main)} {
		slot := stateSlot(id)
		for j, s := range [2]common.Hash{slot, liquiditySlot(slot)} {
			req.AddCall(&ethrpc.Call{ABI: hermesABI, Target: hexutil.Encode(pm[:]), Method: "extsload",
				Params: []any{s}}, []any{&words[2*i+j]})
		}
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, fmt.Errorf("failed to read hermes pools: %w", err)
	}

	h.QuoteIs0 = sister.QuoteIs0
	h.ProtocolFee = decodeState(&h.Sister, &words[0], &words[1])
	decodeState(&h.Main, &words[2], &words[3])
	return json.Marshal(h)
}

// mainID is PoolKey.toId: keccak256 of the key's five ABI words.
func mainID(k *poolKey) common.Hash {
	var buf [160]byte
	var v uint256.Int
	copy(buf[12:32], k.Currency0[:])
	copy(buf[44:64], k.Currency1[:])
	v.SetFromBig(k.Fee)
	v.WriteToArray32((*[32]byte)(buf[64:96]))
	v.SetFromBig(k.TickSpacing) // two's complement for a negative spacing
	v.WriteToArray32((*[32]byte)(buf[96:128]))
	copy(buf[140:160], k.Hooks[:])
	return crypto.Keccak256Hash(buf[:])
}

// stateSlot is StateLibrary._getPoolStateSlot (pools is slot 6); liquidity is 3 words after it.
func stateSlot(id common.Hash) common.Hash {
	return crypto.Keccak256Hash(id[:], common.LeftPadBytes([]byte{6}, 32))
}

func liquiditySlot(state common.Hash) common.Hash {
	var v uint256.Int
	v.SetBytes(state[:])
	return v.AddUint64(&v, 3).Bytes32()
}

// decodeState unpacks slot0 (sqrtPriceX96 160 | tick 24 | protocolFee 24 | lpFee 24) and liquidity,
// returning the protocol fee.
func decodeState(s *poolState, slot0, liq *[32]byte) (protocolFee uint32) {
	s.SqrtP.SetBytes(slot0[12:])
	s.LpFee = uint32(slot0[3])<<16 | uint32(slot0[4])<<8 | uint32(slot0[5])
	s.Liq.SetBytes(liq[16:])
	return uint32(slot0[6])<<16 | uint32(slot0[7])<<8 | uint32(slot0[8])
}

func poolManager(param *uniswapv4.HookParam) (common.Address, error) {
	var staticExtra uniswapv4.StaticExtra
	if param.Pool != nil && json.Unmarshal([]byte(param.Pool.StaticExtra), &staticExtra) == nil &&
		staticExtra.PoolManager != nil {
		return *staticExtra.PoolManager, nil
	}
	if param.Cfg != nil {
		if common.IsHexAddress(param.Cfg.PoolManagerAddress) {
			return common.HexToAddress(param.Cfg.PoolManagerAddress), nil
		} else if pm, ok := uniswapv4.PoolManager[param.Cfg.ChainID]; ok {
			return pm, nil
		}
	}
	return common.Address{}, ErrNotTracked
}

// BeforeSwap prices the capture that takes price from this swap: the pool swaps the capture's input
// with the user's, and the capture's output is not the user's.
func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if !h.Tracked {
		return nil, ErrNotTracked
	} else if h.Stale {
		return nil, ErrStale
	} else if h.Used {
		return nil, ErrUsed
	}
	res := &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int),
		DeltaUnspecified: new(uint256.Int),
		Gas:              hookGas,
	}
	c, ok := planCapture(h.QuoteIs0, &h.Sister, &h.Main, params.SqrtPriceX96, h.ProtocolFee)
	if !ok || c.zeroForOne != params.ZeroForOne {
		return res, nil // a capture in the user's favour is not modelled: the chain only does better
	} else if c.sister.Lt(&h.Lower) || c.sister.Gt(&h.Upper) {
		return nil, ErrAcrossTicks
	}
	// PoolManager rounds the two swaps separately: price this one a hair below them
	var margin uint256.Int
	margin.AddUint64(margin.Rsh(&c.out, 40), roundingMargin)
	c.out.Add(&c.out, &margin)
	if c.in.GtUint64(roundingMargin) {
		c.in.SubUint64(&c.in, roundingMargin)
	}
	if params.CalcOut {
		res.DeltaSpecified.Neg(&c.in)
		res.DeltaUnspecified.Set(&c.out)
	} else {
		res.DeltaSpecified.Set(&c.out)
		res.DeltaUnspecified.Neg(&c.in)
	}
	return res, nil
}

func (h *Hook) UpdateBalance(any) { h.Used = true }

func (h *Hook) NextTrackAt(param *uniswapv4.HookParam) int64 {
	if param == nil || param.TrackedAt == 0 {
		return 0
	}
	return param.TrackedAt + refreshSecs
}

func (h *Hook) LivenessInterval() time.Duration { return livenessInterval }

// TracksActivity: hX holds only chain state.
func (h *Hook) TracksActivity() {}

func (h *Hook) CloneState() uniswapv4.Hook {
	cloned := *h // all state is held by value
	return &cloned
}

var _ uniswapv4.Hook = (*Hook)(nil)
