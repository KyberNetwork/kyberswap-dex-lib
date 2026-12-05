package pancakev3bsc1bp

import (
	"context"
	"fmt"
	"math/big"
	"slices"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	if param == nil || param.Cfg == nil || param.Cfg.ChainID != valueobject.ChainIDBSC ||
		param.RpcClient == nil || param.BlockNumber == nil || param.BlockNumber.Sign() <= 0 ||
		param.Pool == nil || len(param.Pool.Tokens) != 2 ||
		uniswapv4.PoolManagerOf(param.Pool, param.Cfg.ChainID) != uniswapv4.PoolManager[param.Cfg.ChainID] {
		return nil, ErrInvalidState
	}

	// PancakeV3Aggregator strictly rejects native BNB (address(0)) and operates only on ERC-20 tokens.
	// Reject any pool marked native in StaticExtra even if its wrapped address is an ERC-20.
	if param.Pool.StaticExtra != "" {
		var staticExtra uniswapv4.StaticExtra
		if err := json.Unmarshal([]byte(param.Pool.StaticExtra), &staticExtra); err != nil {
			return nil, fmt.Errorf("pancake-v3-bsc-1bp: read static extra: %w", err)
		}
		if staticExtra.IsNative[0] || staticExtra.IsNative[1] {
			return nil, ErrNativeCurrencyNotAllowed
		}
	}

	var pairAddrs [2]common.Address
	for i := range 2 {
		if param.Pool.Tokens[i] == nil || !common.IsHexAddress(param.Pool.Tokens[i].Address) {
			return nil, ErrInvalidState
		}
		addr := common.HexToAddress(param.Pool.Tokens[i].Address)
		if addr == (common.Address{}) {
			return nil, ErrNativeCurrencyNotAllowed
		}
		pairAddrs[i] = addr
	}

	hook := hexutil.Encode(param.HookAddress[:])
	poolID := common.HexToHash(param.Pool.Address)
	request := func() *ethrpc.Request {
		return param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
			SetOverrides(param.Overrides)
	}

	// resolveHookState has already copied the pinned v4 slot0's packed directional fees.
	var shell struct {
		Fees uint64 `json:"pF"`
	}
	if err := json.Unmarshal([]byte(param.Pool.Extra), &shell); err != nil {
		return nil, fmt.Errorf("pancake-v3-bsc-1bp: read v4 slot0 fees: %w", err)
	}
	packedFee := uint32(shell.Fees & 0xffffff)

	var (
		extra   Extra
		feePips *big.Int
		jar     common.Address
	)
	req := request().
		AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "poolIdToExternalPool", Params: []any{poolID},
		}, []any{&extra.Pool}).
		AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "feePips",
		}, []any{&feePips})
	if packedFee != 0 {
		req.AddCall(&ethrpc.Call{ABI: hookABI, Target: hook, Method: "tokenJar"}, []any{&jar})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, fmt.Errorf("pancake-v3-bsc-1bp: read hook config: %w", err)
	}
	if extra.Pool == (common.Address{}) || feePips == nil || !feePips.IsUint64() ||
		feePips.Uint64() > maxAuthorFeePips {
		return nil, ErrInvalidState
	}
	extra.FeePips = uint32(feePips.Uint64())

	if packedFee != 0 && jar == (common.Address{}) {
		// The hook's quote polls for a jar if none is cached. eth_call discards the write.
		if _, err := request().AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "pollTokenJar",
		}, []any{&jar}).Call(); err != nil {
			return nil, fmt.Errorf("pancake-v3-bsc-1bp: poll token jar: %w", err)
		}
	}
	if jar != (common.Address{}) {
		extra.ProtocolFee = [2]uint32{
			(packedFee & 0xfff) * protocolFeeMultiplier,
			(packedFee >> 12) * protocolFeeMultiplier,
		}
	}

	poolAddr := hexutil.Encode(extra.Pool[:])
	var (
		tokens    [2]common.Address
		balances  [2]*big.Int
		fee       *big.Int
		spacing   *big.Int
		liquidity *big.Int
		slot0     struct {
			SqrtPriceX96               *big.Int
			Tick                       *big.Int
			ObservationIndex           uint16
			ObservationCardinality     uint16
			ObservationCardinalityNext uint16
			FeeProtocol                uint32
			Unlocked                   bool
		}
	)
	poolReq := request()
	for i, method := range []string{"token0", "token1"} {
		poolReq.
			AddCall(&ethrpc.Call{ABI: poolABI, Target: poolAddr, Method: method}, []any{&tokens[i]}).
			AddCall(&ethrpc.Call{
				ABI: abi.Erc20ABI, Target: param.Pool.Tokens[i].Address, Method: abi.Erc20BalanceOfMethod,
				Params: []any{extra.Pool},
			}, []any{&balances[i]})
	}
	poolReq.
		AddCall(&ethrpc.Call{ABI: poolABI, Target: poolAddr, Method: "fee"}, []any{&fee}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: poolAddr, Method: "tickSpacing"}, []any{&spacing}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: poolAddr, Method: "liquidity"}, []any{&liquidity}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: poolAddr, Method: "slot0"}, []any{&slot0})
	if _, err := poolReq.Aggregate(); err != nil {
		return nil, fmt.Errorf("pancake-v3-bsc-1bp: read backing pool: %w", err)
	}
	if !slot0.Unlocked ||
		fee == nil || !fee.IsUint64() || fee.Uint64() >= uint64(uniswapv3.FeeMax) ||
		spacing == nil || spacing.Sign() <= 0 || spacing.BitLen() > 23 ||
		liquidity == nil || liquidity.Sign() < 0 || liquidity.BitLen() > 128 ||
		slot0.SqrtPriceX96 == nil || slot0.SqrtPriceX96.Sign() <= 0 ||
		slot0.Tick == nil || !slot0.Tick.IsInt64() {
		return nil, ErrInvalidState
	}

	extra.Fee = uint32(fee.Uint64())
	extra.TickSpacing = int(spacing.Int64())
	if extra.State.SqrtPriceX96.SetFromBig(slot0.SqrtPriceX96) ||
		extra.State.Liquidity.SetFromBig(liquidity) {
		return nil, ErrInvalidState
	}
	extra.State.Tick = int(slot0.Tick.Int64())
	if extra.State.Tick < uniswapv3.MinTick || extra.State.Tick > uniswapv3.MaxTick {
		return nil, ErrInvalidState
	}
	for i := range 2 {
		if tokens[i] == (common.Address{}) || tokens[i] != pairAddrs[i] ||
			balances[i] == nil || balances[i].Sign() < 0 {
			return nil, ErrInvalidState
		}
		if extra.State.Reserves[i].SetFromBig(balances[i]) {
			return nil, ErrInvalidState
		}
	}

	if err := extra.readTicks(request, poolAddr); err != nil {
		return nil, err
	}
	if err := validateSqrtPriceForTick(extra.State.Tick, extra.State.SqrtPriceX96); err != nil {
		return nil, fmt.Errorf("pancake-v3-bsc-1bp: validate price/tick: %w", err)
	}
	var tickSqrtPrices []uint256.Int
	if len(extra.Ticks) == 0 {
		// Publish an empty unquotable state rather than failing Track so stale liquidity is never quoted.
		extra.State.Liquidity.Clear()
	} else {
		var err error
		tickSqrtPrices, err = validateTicks(extra.Ticks, extra.TickSpacing)
		if err != nil {
			return nil, fmt.Errorf("pancake-v3-bsc-1bp: validate ticks: %w", err)
		}
	}

	h.Extra = extra
	h.tickSqrtPrices = tickSqrtPrices
	return json.Marshal(&extra)
}

func (e *Extra) readTicks(request func() *ethrpc.Request, poolAddr string) error {
	minComp := uniswapv3.MinTick / e.TickSpacing
	if uniswapv3.MinTick%e.TickSpacing != 0 {
		minComp--
	}
	maxComp := uniswapv3.MaxTick / e.TickSpacing
	minWord := minComp >> 8
	maxWord := maxComp >> 8

	var tickIndices []int
	for start := minWord; start <= maxWord; start += bitmapBatchSize {
		end := min(start+bitmapBatchSize-1, maxWord)
		count := end - start + 1
		bitmaps := make([]*big.Int, count)
		req := request()
		for i := range count {
			w := int16(start + i)
			req.AddCall(&ethrpc.Call{
				ABI: poolABI, Target: poolAddr, Method: "tickBitmap", Params: []any{w},
			}, []any{&bitmaps[i]})
		}
		if _, err := req.Aggregate(); err != nil {
			return fmt.Errorf("pancake-v3-bsc-1bp: read tickBitmap: %w", err)
		}
		for i, bm := range bitmaps {
			if bm == nil || bm.Sign() == 0 {
				continue
			}
			word := start + i
			for bit := range 256 {
				if bm.Bit(bit) != 0 {
					idx := ((word << 8) + bit) * e.TickSpacing
					if idx >= uniswapv3.MinTick && idx <= uniswapv3.MaxTick {
						tickIndices = append(tickIndices, idx)
					}
				}
			}
		}
	}

	slices.Sort(tickIndices)
	if len(tickIndices) == 0 {
		e.Ticks = nil
		return nil
	}

	type rawTick struct {
		LiquidityGross                 *big.Int
		LiquidityNet                   *big.Int
		FeeGrowthOutside0X128          *big.Int
		FeeGrowthOutside1X128          *big.Int
		TickCumulativeOutside          *big.Int
		SecondsPerLiquidityOutsideX128 *big.Int
		SecondsOutside                 uint32
		Initialized                    bool
	}

	ticks := make([]uniswapv3.TickU256, 0, len(tickIndices))
	for start := 0; start < len(tickIndices); start += ticksBatchSize {
		end := min(start+ticksBatchSize, len(tickIndices))
		raw := make([]rawTick, end-start)
		req := request()
		for i := range raw {
			req.AddCall(&ethrpc.Call{
				ABI: poolABI, Target: poolAddr, Method: "ticks",
				Params: []any{big.NewInt(int64(tickIndices[start+i]))},
			}, []any{&raw[i]})
		}
		if _, err := req.Aggregate(); err != nil {
			return fmt.Errorf("pancake-v3-bsc-1bp: read ticks: %w", err)
		}
		for i, rt := range raw {
			if !rt.Initialized || rt.LiquidityGross == nil || rt.LiquidityGross.Sign() <= 0 ||
				rt.LiquidityGross.BitLen() > 128 || rt.LiquidityNet == nil {
				continue
			}
			var gross uint256.Int
			if gross.SetFromBig(rt.LiquidityGross) {
				return ErrInvalidState
			}
			net, err := int256.FromBig(rt.LiquidityNet)
			if err != nil {
				return ErrInvalidState
			}
			ticks = append(ticks, uniswapv3.TickU256{
				Index:          tickIndices[start+i],
				LiquidityGross: &gross,
				LiquidityNet:   net,
			})
		}
	}

	if len(ticks) == 0 {
		e.Ticks = nil
		return nil
	}
	e.Ticks = ticks
	return nil
}
