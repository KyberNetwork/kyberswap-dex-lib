package aquaspace

import (
	"context"
	"fmt"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	if param.Cfg == nil || param.Cfg.ChainID != valueobject.ChainIDAvalancheCChain ||
		param.RpcClient == nil || param.BlockNumber == nil || param.BlockNumber.Sign() <= 0 ||
		param.Pool == nil || len(param.Pool.Tokens) != 2 ||
		uniswapv4.PoolManagerOf(param.Pool, param.Cfg.ChainID) != uniswapv4.PoolManager[param.Cfg.ChainID] {
		return nil, ErrInvalidState
	}

	hook := hexutil.Encode(param.HookAddress[:])
	poolID := common.HexToHash(param.Pool.Address)
	request := func() *ethrpc.Request {
		return param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
			SetOverrides(param.Overrides)
	}

	var extra Extra
	// The constructor fixes this mapping. Read it from the hook so the tracker never
	// needs a per-pool address table.
	if _, err := request().AddCall(&ethrpc.Call{
		ABI: hookABI, Target: hook, Method: "venueForPool", Params: []any{poolID},
	}, []any{&extra.Venue}).Call(); err != nil {
		return nil, fmt.Errorf("aquaspace: read venue: %w", err)
	}
	if extra.Venue == (common.Address{}) {
		return nil, ErrInvalidState
	}

	venue := hexutil.Encode(extra.Venue[:])
	var (
		tokens       [2]common.Address
		balances     [2]*big.Int
		fee, spacing *big.Int
		liquidity    *big.Int
		reserves     struct{ Reserve0, Reserve1 *big.Int }
		price        struct{ Price, Nearest *big.Int }
	)
	req := request()
	for i, method := range []string{"token0", "token1"} {
		if param.Pool.Tokens[i] == nil || !common.IsHexAddress(param.Pool.Tokens[i].Address) {
			return nil, ErrInvalidState
		}
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: venue, Method: method}, []any{&tokens[i]}).
			AddCall(&ethrpc.Call{
				ABI: abi.Erc20ABI, Target: param.Pool.Tokens[i].Address, Method: abi.Erc20BalanceOfMethod,
				Params: []any{extra.Venue},
			}, []any{&balances[i]})
	}
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: venue, Method: "swapFee"}, []any{&fee}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: venue, Method: "tickSpacing"}, []any{&spacing}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: venue, Method: "liquidity"}, []any{&liquidity}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: venue, Method: "getReserves"}, []any{&reserves}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: venue, Method: "getPriceAndNearestTicks"}, []any{&price})

	// resolveHookState has already copied the pinned v4 slot0's packed directional fees.
	var shell struct {
		Fees uint64 `json:"pF"`
	}
	if err := json.Unmarshal([]byte(param.Pool.Extra), &shell); err != nil {
		return nil, fmt.Errorf("aquaspace: read v4 slot0 fees: %w", err)
	}
	packedFee := uint32(shell.Fees & 0xffffff)
	var jar common.Address
	if packedFee != 0 {
		req.AddCall(&ethrpc.Call{ABI: hookABI, Target: hook, Method: "tokenJar"}, []any{&jar})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, fmt.Errorf("aquaspace: read backing pool: %w", err)
	}
	if packedFee != 0 && jar == (common.Address{}) {
		// The hook's quote polls for a jar if none is cached. eth_call discards the write.
		if _, err := request().AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "pollTokenJar",
		}, []any{&jar}).Call(); err != nil {
			return nil, fmt.Errorf("aquaspace: poll token jar: %w", err)
		}
	}
	if jar != (common.Address{}) {
		extra.ProtocolFee = [2]uint32{(packedFee & 0xfff) * protocolFeeMultiplier, (packedFee >> 12) * protocolFeeMultiplier}
	}
	if fee == nil || fee.Uint64() >= uint64(uniswapv3.FeeMax) || spacing == nil ||
		spacing.Sign() <= 0 || spacing.BitLen() > 23 || liquidity == nil ||
		reserves.Reserve0 == nil || reserves.Reserve1 == nil || price.Price == nil || price.Price.Sign() <= 0 ||
		price.Nearest == nil {
		return nil, ErrInvalidState
	}
	extra.Fee, extra.TickSpacing = uint32(fee.Uint64()), int(spacing.Int64())
	extra.State.Price.SetFromBig(price.Price)
	extra.State.Liquidity.SetFromBig(liquidity)
	extra.State.Nearest = int(price.Nearest.Int64())
	for i, reserve := range [2]*big.Int{reserves.Reserve0, reserves.Reserve1} {
		if tokens[i] == (common.Address{}) || tokens[i] != common.HexToAddress(param.Pool.Tokens[i].Address) ||
			balances[i] == nil {
			return nil, ErrInvalidState
		}
		extra.State.Reserves[i].SetFromBig(reserve)
		extra.State.Balances[i].SetFromBig(balances[i])
	}

	if err := extra.readTicks(request, venue); err != nil {
		return nil, err
	}
	h.Extra = extra
	return json.Marshal(&extra)
}

// readTicks batches the two ends of the initialized tick list on every round. AquaQuote
// rejects crossing its seventeenth tick. Keep one extra node on either side for the
// boundary of an uncrossed final step.
func (e *Extra) readTicks(request func() *ethrpc.Request, venue string) error {
	type rawTick struct {
		Previous, Next, Liquidity            *big.Int
		FeeGrowthOutside0, FeeGrowthOutside1 *big.Int
		SecondsPerLiquidityOutside           *big.Int
	}
	e.Ticks = make(map[int]*tick)
	edge := [2]int{e.State.Nearest, e.State.Nearest}
	done := [2]bool{}
	for depth := 0; depth <= maxCrosses+1; depth++ {
		var raw [2]rawTick
		req := request()
		for i, index := range edge {
			if done[i] || (i == 1 && depth == 0) {
				continue
			}
			req.AddCall(&ethrpc.Call{
				ABI: poolABI, Target: venue, Method: "ticks", Params: []any{big.NewInt(int64(index))},
			}, []any{&raw[i]})
		}
		switch len(req.Calls) {
		case 0:
			return nil
		case 1:
			if _, err := req.Call(); err != nil {
				return fmt.Errorf("aquaspace: read tick: %w", err)
			}
		default:
			if _, err := req.Aggregate(); err != nil {
				return fmt.Errorf("aquaspace: read ticks: %w", err)
			}
		}
		if depth == 0 {
			raw[1] = raw[0]
		}
		for i, index := range edge {
			if done[i] {
				continue
			}
			if raw[i].Previous == nil || raw[i].Next == nil || raw[i].Liquidity == nil ||
				index < uniswapv3.MinTick || index > uniswapv3.MaxTick {
				return ErrInvalidState
			}
			t := &tick{Previous: int(raw[i].Previous.Int64()), Next: int(raw[i].Next.Int64())}
			t.Liquidity.SetFromBig(raw[i].Liquidity)
			e.Ticks[index] = t
			if i == 0 {
				done[i] = index == uniswapv3.MinTick
				edge[i] = t.Previous
			} else {
				done[i] = index == uniswapv3.MaxTick
				edge[i] = t.Next
			}
			if !done[i] && (i == 0 && edge[i] >= index || i == 1 && edge[i] <= index) {
				return ErrInvalidState
			}
		}
	}
	return nil
}
