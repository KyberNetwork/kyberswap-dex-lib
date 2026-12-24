package doppler

import (
	"context"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type DHook struct { // scheduled
	uniswapv4.Hook `json:"-"`
	IDHook         `json:"-"`
	Asset          common.Address  `json:"a"`
	DHook          common.Address  `json:"h"`
	HookExtra      json.RawMessage `json:"e"`
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	var dHook DHook
	_ = param.HookExtra.Unmarshal(&dHook)
	dHook.Hook = &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4Doppler}
	if f := DHooks[dHook.DHook]; f != nil {
		dHook.IDHook = f(dHook.HookExtra)
	}
	return &dHook
}, InitializerAddresses...)

type PoolState struct {
	Numeraire                     common.Address
	TotalTokensOnBondingCurve     *uint256.Int
	DopplerHook                   common.Address
	GraduationDopplerHookCalldata []byte
	Status                        uint8
	PoolKey                       uniswapv4.PoolKey
	FarTick                       int32
}

func (h *DHook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	var poolState, poolState2 PoolState

	req := param.RpcClient.NewRequest().SetContext(ctx)
	paramHook := hexutil.Encode(param.HookAddress[:])
	var err error
	if h.Asset != valueobject.AddrZero {
		_, err = req.AddCall(&ethrpc.Call{
			ABI:    poolStateABI,
			Target: paramHook,
			Method: "getState",
			Params: []any{h.Asset},
		}, []any{&poolState}).Call()
	} else {
		_, err = req.AddCall(&ethrpc.Call{
			ABI:    poolStateABI,
			Target: paramHook,
			Method: "getState",
			Params: []any{common.HexToAddress(param.Pool.Tokens[0].Address)},
		}, []any{&poolState}).AddCall(&ethrpc.Call{
			ABI:    poolStateABI,
			Target: paramHook,
			Method: "getState",
			Params: []any{common.HexToAddress(param.Pool.Tokens[1].Address)},
		}, []any{&poolState2}).TryAggregate()
	}
	if err != nil {
		return nil, err
	}

	if h.Asset == valueobject.AddrZero {
		if poolState.Numeraire == valueobject.AddrZero {
			poolState = poolState2
			h.Asset = poolState.PoolKey.Currency1
		} else {
			h.Asset = poolState.PoolKey.Currency0
		}
	}
	if h.DHook != poolState.DopplerHook {
		h.DHook = poolState.DopplerHook
		if f := DHooks[h.DHook]; f != nil {
			h.IDHook = f(h.HookExtra)
		}
	}

	if h.IDHook != nil {
		if h.HookExtra, err = h.IDHook.Track(ctx, param, h); err != nil {
			return nil, err
		}
	}

	return json.Marshal(h)
}

func (h *DHook) AfterSwap(params *uniswapv4.AfterSwapParams) (*uniswapv4.AfterSwapResult, error) {
	if h.IDHook != nil {
		return h.IDHook.AfterSwap(params, h)
	}
	return h.Hook.AfterSwap(params)
}

type IDHook interface {
	Track(ctx context.Context, param *uniswapv4.HookParam, dExtra *DHook) (json.RawMessage, error)
	AfterSwap(params *uniswapv4.AfterSwapParams, dExtra *DHook) (*uniswapv4.AfterSwapResult, error)
}

// Fee denominators (MAX_SWAP_FEE) differ across deployed RehypeTypes.sol generations:
// the first generation used 0.8e6, the 2026-03 refactor changed it to 1e6
// ("Maximum swap fee denominator (1e6 = 100%)"). Verified on-chain against
// 0x9982538F41f2ae29ddb9d3D9307010052984FDbB (base): a swap with core output
// 806621420570090 wei and currentFee 10500 transferred exactly
// floor(806621420570090*10500/1e6) = 8469524915985 wei of hook fees.
const (
	maxSwapFeeV1 int64 = 800_000   // pre-refactor deployments
	maxSwapFeeV2 int64 = 1_000_000 // post-refactor deployments
)

// RehypeDHook holds the fee schedule for a RehypeDopplerHook pool.
// All fields nil means no fee (fee = 0).
// StartFee only (EndFee/StartingTime/DurationSeconds nil) means static fee = StartFee.
// All four set means a linear decay from StartFee → EndFee over DurationSeconds starting at StartingTime.
type RehypeDHook struct {
	StartFee        int64 `json:"s,omitempty"`
	EndFee          int64 `json:"e,omitempty"`
	StartingTime    int64 `json:"t,omitempty"`
	DurationSeconds int64 `json:"d,omitempty"`
	// FeeLegs[i] = the extra afterSwap work (feeLegLp, feeLegBuybackSwap bits) when the fee is taken in currency i,
	// from getFeeDistributionInfo.
	FeeLegs [2]uint8 `json:"l,omitempty"`

	// feeDenominator is the MAX_SWAP_FEE constant of the deployed hook generation this
	// instance models. Derived from DHooks at construction; never persisted.
	feeDenominator int64
}

func NewRehypeDHook(dExtra json.RawMessage) IDHook {
	return newRehypeDHook(dExtra, maxSwapFeeV1)
}

func NewRehypeDHookV2(dExtra json.RawMessage) IDHook {
	return newRehypeDHook(dExtra, maxSwapFeeV2)
}

func newRehypeDHook(dExtra json.RawMessage, feeDenominator int64) IDHook {
	var hook RehypeDHook
	_ = json.Unmarshal(dExtra, &hook)
	hook.feeDenominator = feeDenominator
	return &hook
}

// feeDistributionRPC is the ABI decode target for getFeeDistributionInfo.
type feeDistributionRPC struct {
	AssetFeesToAssetBuybackWad         *uint256.Int
	AssetFeesToNumeraireBuybackWad     *uint256.Int
	AssetFeesToBeneficiaryWad          *uint256.Int
	AssetFeesToLpWad                   *uint256.Int
	NumeraireFeesToAssetBuybackWad     *uint256.Int
	NumeraireFeesToNumeraireBuybackWad *uint256.Int
	NumeraireFeesToBeneficiaryWad      *uint256.Int
	NumeraireFeesToLpWad               *uint256.Int
}

// feeLegsByCurrency returns the extra afterSwap work when the swap fee is taken in currency0 and in currency1: a share
// for LP runs the rebalance search, a swap and a full-range liquidity add; a buyback into the other token runs a swap.
// Direct buybacks and beneficiary shares are plain transfers.
func (d *feeDistributionRPC) feeLegsByCurrency(assetIsToken0 bool) [2]uint8 {
	legs := func(lp, buybackSwap *uint256.Int) (l uint8) {
		if lp != nil && !lp.IsZero() {
			l |= feeLegLp
		}
		if buybackSwap != nil && !buybackSwap.IsZero() {
			l |= feeLegBuybackSwap
		}
		return l
	}
	asset := legs(d.AssetFeesToLpWad, d.AssetFeesToNumeraireBuybackWad)
	numeraire := legs(d.NumeraireFeesToLpWad, d.NumeraireFeesToAssetBuybackWad)
	if assetIsToken0 {
		return [2]uint8{asset, numeraire}
	}
	return [2]uint8{numeraire, asset}
}

// feeScheduleRPC is the ABI decode target for getFeeSchedule.
type feeScheduleRPC struct {
	StartingTime    int64
	StartFee        int64
	EndFee          int64
	LastFee         int64
	DurationSeconds int64
}

type HookFees struct {
	Fees0             *uint256.Int
	Fees1             *uint256.Int
	BeneficiaryFees0  *uint256.Int
	BeneficiaryFees1  *uint256.Int
	AirlockOwnerFees0 *uint256.Int
	AirlockOwnerFees1 *uint256.Int
	CustomFee         int64
}

func (h *RehypeDHook) Track(ctx context.Context, param *uniswapv4.HookParam, dHook *DHook) (json.RawMessage, error) {
	var rpc feeScheduleRPC
	var legacy HookFees
	var distribution feeDistributionRPC
	poolID := common.HexToHash(param.Pool.Address)
	target := hexutil.Encode(dHook.DHook[:])

	_, _ = param.RpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{
			ABI:    rehypeDopplerHookABI,
			Target: target,
			Method: "getFeeSchedule",
			Params: []any{poolID},
		}, []any{&rpc}).
		AddCall(&ethrpc.Call{
			ABI:    rehypeDopplerHookABI,
			Target: target,
			Method: "getHookFees",
			Params: []any{poolID},
		}, []any{&legacy}).
		AddCall(&ethrpc.Call{
			ABI:    rehypeDopplerHookABI,
			Target: target,
			Method: "getFeeDistributionInfo",
			Params: []any{poolID},
		}, []any{&distribution}).TryAggregate()

	h.FeeLegs = distribution.feeLegsByCurrency(
		len(param.Pool.Tokens) == 2 && common.HexToAddress(param.Pool.Tokens[0].Address) == dHook.Asset)

	if rpc.StartFee == 0 {
		// Older contracts without getFeeSchedule: fall back to static customFee.
		if legacy.CustomFee > 0 {
			h.StartFee = legacy.CustomFee
		}
		// else: all 0 → fee 0
	} else if rpc.EndFee == 0 || rpc.EndFee == rpc.StartFee || rpc.DurationSeconds == 0 {
		// No decay — collapse to static.
		h.StartFee = rpc.StartFee
	} else {
		// Decaying schedule: check if already fully decayed at track time.
		startingTime := rpc.StartingTime
		elapsed := time.Now().Unix()
		if startingTime != 0 {
			elapsed -= startingTime
		}
		if elapsed >= rpc.DurationSeconds {
			h.StartFee = rpc.EndFee // already done; store flat
		} else {
			h.StartFee = rpc.StartFee
			h.EndFee = rpc.EndFee
			h.StartingTime = rpc.StartingTime
			h.DurationSeconds = rpc.DurationSeconds
		}
	}

	return json.Marshal(h)
}

// getCurrentFee mirrors the on-chain _getCurrentFee(poolId) logic (without the lastFee shortcut).
func (h *RehypeDHook) getCurrentFee() int64 {
	if h.StartFee == 0 {
		return 0
	}
	// Static fee (no decay fields set).
	if h.DurationSeconds == 0 {
		return h.StartFee
	}

	elapsed := time.Now().Unix() - h.StartingTime
	if elapsed <= 0 {
		return h.StartFee
	} else if elapsed >= h.DurationSeconds {
		return h.EndFee
	}
	// Linear decay: startFee - (startFee - endFee) * elapsed / durationSeconds
	return h.StartFee - (h.StartFee-h.EndFee)*elapsed/h.DurationSeconds
}

func (h *RehypeDHook) AfterSwap(params *uniswapv4.AfterSwapParams, _ *DHook) (*uniswapv4.AfterSwapResult, error) {
	currentFee := h.getCurrentFee()
	if currentFee == 0 {
		return &uniswapv4.AfterSwapResult{HookFee: new(uint256.Int), Gas: rehypeGas}, nil
	}
	// The executed swap is exact-in, so the fee is taken in the output token: currency1 when zeroForOne.
	gas, legs := rehypeGas, h.FeeLegs[lo.Ternary(params.ZeroForOne, 1, 0)]
	if legs&feeLegLp != 0 {
		gas += rehypeLpGas
	}
	if legs&feeLegBuybackSwap != 0 {
		gas += rehypeBuybackSwapGas
	}
	feeBase := lo.Ternary(params.CalcOut, params.AmountOut, params.AmountIn)
	denominator := h.feeDenominator
	if denominator == 0 { // zero-value instances keep the legacy shared denominator
		denominator = maxSwapFeeV1
	}
	return &uniswapv4.AfterSwapResult{
		HookFee: big256.MulDivDown(new(uint256.Int), uint256.NewInt(uint64(currentFee)), feeBase, uint256.NewInt(uint64(denominator))),
		Gas:     gas,
	}, nil
}
