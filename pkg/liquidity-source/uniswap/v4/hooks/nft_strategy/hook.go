package nftstrat

import (
	"context"
	"errors"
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

const (
	BlockTime = 12
)

type Hook struct {
	uniswapv4.Hook `json:"-"`
	DeploymentTime int64 `json:"dT,omitempty"`
	Fee            int64 `json:"f,omitempty"`
	// Factory is the strategy token's factory when that factory can restrict routers, the zero address when it
	// can't, and nil until it is read. Which of these it is never changes.
	Factory *common.Address `json:"fa,omitempty"`
	// RouterRestrict is whether the factory restricts routers and hasn't listed Config.Executor. Its owner can
	// change either at any time.
	RouterRestrict bool `json:"rR,omitempty"`
}

var ErrRouterRestricted = errors.New("nftstrat: token transfers are restricted to listed routers and the executor is not one")

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &Hook{Hook: &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4NftStrategy}}
	_ = param.HookExtra.Unmarshal(&hook)
	return hook
}, HookAddresses...)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	if param.HookAddress == PunkHookAddress {
		return json.RawMessage(param.HookExtra), nil
	}
	if param.HookExtra == nil {
		h.trackFee(ctx, param)
	}
	if err := h.trackRouterRestrict(ctx, param); err != nil {
		return nil, err
	}
	return json.Marshal(h)
}

func (h *Hook) trackFee(ctx context.Context, param *uniswapv4.HookParam) {
	var deploymentBlock int64
	hookAddr := hexutil.Encode(param.HookAddress[:])
	resp, err := param.RpcClient.NewRequest().SetContext(ctx).SetOverrides(param.Overrides).AddCall(&ethrpc.Call{
		ABI:    hookABI,
		Target: hookAddr,
		Method: "deploymentBlock",
		Params: []any{common.HexToAddress(param.Pool.Tokens[1].Address)},
	}, []any{&deploymentBlock}).AddCall(&ethrpc.Call{
		ABI:    hookABI,
		Target: hookAddr,
		Method: "fee",
	}, []any{&h.Fee}).AddCall(&ethrpc.Call{
		ABI:    hookABI,
		Target: hookAddr,
		Method: "calculateFee",
		Params: []any{true},
	}, []any{&h.Fee}).TryBlockAndAggregate()
	if err != nil {
		return
	}

	if resp.BlockNumber != nil && deploymentBlock > 0 {
		h.DeploymentTime = time.Now().Unix() - BlockTime*(resp.BlockNumber.Int64()-deploymentBlock)
	}
}

// trackRouterRestrict reads on every refresh whether the token factory restricts routers and lists the executor.
// Tokens whose factory has no such switch are asked once.
func (h *Hook) trackRouterRestrict(ctx context.Context, param *uniswapv4.HookParam) error {
	newRequest := func() *ethrpc.Request {
		return param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
			SetOverrides(param.Overrides)
	}

	var factory common.Address
	if h.Factory != nil {
		factory = *h.Factory
	} else if _, err := newRequest().AddCall(&ethrpc.Call{
		ABI:    strategyABI,
		Target: param.Pool.Tokens[1].Address,
		Method: "factory",
	}, []any{&factory}).TryAggregate(); err != nil {
		return err
	}

	if factory != (common.Address{}) {
		var restrict, listed bool
		target := hexutil.Encode(factory[:])
		req := newRequest().AddCall(&ethrpc.Call{
			ABI:    strategyABI,
			Target: target,
			Method: "routerRestrict",
		}, []any{&restrict})
		if common.IsHexAddress(param.Cfg.Executor) {
			req.AddCall(&ethrpc.Call{
				ABI:    strategyABI,
				Target: target,
				Method: "listOfRouters",
				Params: []any{common.HexToAddress(param.Cfg.Executor)},
			}, []any{&listed})
		}
		if resp, err := req.TryAggregate(); err != nil {
			return err
		} else if resp.Result[0] {
			h.RouterRestrict = restrict && !listed
		} else if h.Factory == nil {
			factory = common.Address{}
		}
	}
	h.Factory = &factory
	return nil
}

// AfterSwap also refuses both directions while the factory restricts routers and hasn't listed the executor: the
// token then reverts with NotValidRouter on any transfer between two addresses the factory hasn't listed, except out
// of the PoolManager, so the executor can neither receive the token from the user nor send it to them.
func (h *Hook) AfterSwap(params *uniswapv4.AfterSwapParams) (*uniswapv4.AfterSwapResult, error) {
	if h.RouterRestrict {
		return nil, ErrRouterRestricted
	}
	fee := uint256.NewInt(uint64(h.calculateFee(params.ZeroForOne)))
	return &uniswapv4.AfterSwapResult{
		HookFee: big256.MulDivDown(new(uint256.Int),
			lo.Ternary(params.CalcOut, params.AmountOut, params.AmountIn), fee, big256.UBasisPoint),
	}, nil
}

var (
	DefaultFee     int64 = 1000 // 10%
	StartingBuyFee int64 = 9500 // 95%
)

func (h *Hook) calculateFee(isBuying bool) int64 {
	if h.Fee > 0 {
		return h.Fee
	} else if !isBuying || h.DeploymentTime == 0 {
		return DefaultFee
	}

	blocksPassed := (time.Now().Unix() - h.DeploymentTime) / BlockTime
	feeReductions := (blocksPassed / 5) * 100 // bips to subtract

	maxReducible := StartingBuyFee - DefaultFee // assumes invariant holds
	if feeReductions >= maxReducible {
		return DefaultFee
	}
	return StartingBuyFee - feeReductions
}
