package angstrom

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/samber/lo"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var ErrOutdatedAttestations = errors.New("outdated attestations")

type Hook struct {
	uniswapv4.Hook

	hook   common.Address
	asset0 common.Address
	asset1 common.Address

	extra HookExtra

	attestationController *AttestationController
	staleCheck            bool
}

var _ = uniswapv4.RegisterHooksFactory(NewHook, HookAddresses...)

func NewHook(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &Hook{
		Hook: &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4Angstrom},
		hook: param.HookAddress, staleCheck: param.StaleCheck,
	}

	if param.Pool != nil {
		hook.asset0 = common.HexToAddress(param.Pool.Tokens[0].Address)
		hook.asset1 = common.HexToAddress(param.Pool.Tokens[1].Address)
	}

	_ = param.HookExtra.Unmarshal(&hook.extra)

	hookCfgProperties, exist := param.Cfg.HookConfigs[param.HookAddress]
	if exist {
		var hookCfg HookConfig
		data, err := json.Marshal(hookCfgProperties)
		if err != nil {
			return hook
		}

		if err := json.Unmarshal(data, &hookCfg); err != nil {
			return hook
		}

		hook.attestationController = GetAttestationController(hookCfg)
	}

	return hook
}

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	var extra HookExtra
	_ = param.HookExtra.Unmarshal(&extra)

	req := param.RpcClient.NewRequest().SetContext(ctx).SetOverrides(param.Overrides)
	if param.BlockNumber != nil {
		req.SetBlockNumber(param.BlockNumber)
	}

	key := keyFromAssetsUnchecked(h.asset0, h.asset1)
	slot := calculateUnlockedFeeSlot(key, StorageSlotUnlockedFeesVariable)

	var extsloadRes *big.Int

	req.AddCall(&ethrpc.Call{
		ABI:    hookABI,
		Target: h.hook.Hex(),
		Method: "extsload",
		Params: []any{slot.Big()},
	}, []any{&extsloadRes})

	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	unlockedFee, protocolUnlockedFee := extractUnlockedFee(extsloadRes)
	extra.UnlockedFee = unlockedFee
	extra.ProtocolUnlockedFee = protocolUnlockedFee

	if h.attestationController != nil {
		attestations, attestationTime := h.attestationController.GetLatestAttestations()
		if len(attestations) > 0 {
			extra.LatestAttestations = attestations
			extra.LatestAttestationsTime = attestationTime.Unix()
		}
	}

	return json.Marshal(extra)
}

// ExpiresAt is when BeforeSwap starts to refuse the attestations under StaleCheck: one minute after
// LatestAttestationsTime.
func (h *Hook) ExpiresAt() time.Time {
	if !h.staleCheck {
		return time.Time{}
	}
	return pool.StaleAt(h.extra.LatestAttestationsTime, time.Minute)
}

func (h *Hook) BeforeSwap(_ *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if h.staleCheck && time.Since(time.Unix(h.extra.LatestAttestationsTime, 0)) > time.Minute {
		return nil, ErrOutdatedAttestations
	}

	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   bignumber.ZeroBI,
		DeltaUnspecified: bignumber.ZeroBI,
		SwapFee:          uniswapv4.FeeAmount(h.extra.UnlockedFee.Uint64()),

		SwapInfo: SwapInfo{
			Adapter:      Adapter,
			Attestations: h.extra.LatestAttestations,
		},
	}, nil
}

func (h *Hook) AfterSwap(params *uniswapv4.AfterSwapParams) (*uniswapv4.AfterSwapResult, error) {
	exactIn := params.CalcOut
	targetAmount := params.AmountOut

	var tmp big.Int

	fee := lo.Ternary(
		exactIn,

		new(big.Int).Div(
			tmp.Mul(targetAmount, h.extra.ProtocolUnlockedFee),
			ONE_E6,
		),

		new(big.Int).Sub(
			tmp.Div(
				tmp.Mul(targetAmount, ONE_E6),
				tmp.Sub(ONE_E6, h.extra.ProtocolUnlockedFee),
			),
			targetAmount,
		),
	)

	return &uniswapv4.AfterSwapResult{
		HookFee: fee,
	}, nil
}
