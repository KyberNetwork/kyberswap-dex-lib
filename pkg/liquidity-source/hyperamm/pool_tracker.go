package hyperamm

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	valantisstex "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/valantis-stex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

// PoolTracker refreshes the mutable on-chain state of each HyperAMM pool.
type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	logger.Infof("hyperamm: refreshing pool %s", p.Address)

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}

	// No decimals guard here: pool-service fills token decimals AFTER the tracker
	// returns, so erroring on zero decimals would block the pool forever. The
	// simulator refuses to quote until decimals are set (NewPoolSimulator).
	swapFeeModuleAddr := staticExtra.SwapFeeModule

	// ── Phase 1: size the fee grid ─────────────────────────────────────────────
	// Fair prices and available liquidity only give maxIn per direction; nothing
	// read here is stored. No block pinning: the fee module reads HyperCore L1
	// state through precompiles that revert on historical blocks (custom error
	// 0x7ca69137), and HyperEVM produces ~1s blocks, so a pinned refresh would
	// fail constantly. Phase 2 re-reads every stored value in ONE multicall, so
	// the whole snapshot comes from that call's block even if this one is older.
	// With zero decimals (pool-service fills them after this refresh) nothing
	// from this phase is used: skip the call; the simulator refuses to quote
	// until the next refresh with decimals set.
	var gridAmounts [2][]*uint256.Int
	precision := big256.TenPow(18 + p.Tokens[1].Decimals - p.Tokens[0].Decimals)
	if p.Tokens[0].Decimals != 0 && p.Tokens[1].Decimals != 0 {
		var (
			gridPrice0To1, gridPrice1To0 *big.Int
			gridLiquidity                struct {
				Token0Amount, Token1Amount *big.Int
			}
		)
		if _, err := t.ethrpcClient.NewRequest().
			SetContext(ctx).
			SetOverrides(overrides).
			AddCall(&ethrpc.Call{
				ABI:    hyperAMMSwapFeeModuleABI,
				Target: swapFeeModuleAddr,
				Method: "fairPriceInScale18",
				Params: []any{true},
			}, []any{&gridPrice0To1}).
			AddCall(&ethrpc.Call{
				ABI:    hyperAMMSwapFeeModuleABI,
				Target: swapFeeModuleAddr,
				Method: "fairPriceInScale18",
				Params: []any{false},
			}, []any{&gridPrice1To0}).
			AddCall(&ethrpc.Call{
				ABI:    hyperAMMLensABI,
				Target: t.config.Lens,
				Method: "getAvailableLiquidity",
				Params: []any{common.HexToAddress(p.Address)},
			}, []any{&gridLiquidity}).
			Aggregate(); err != nil {
			return p, err
		}

		gfp01, err := stateU256(gridPrice0To1, "fairPrice0To1")
		if err != nil {
			return p, err
		}
		gfp10, err := stateU256(gridPrice1To0, "fairPrice1To0")
		if err != nil {
			return p, err
		}
		gr0, err := stateU256(gridLiquidity.Token0Amount, "reserve0")
		if err != nil {
			return p, err
		}
		gr1, err := stateU256(gridLiquidity.Token1Amount, "reserve1")
		if err != nil {
			return p, err
		}

		// The fee grows with swap size (imbalance penalty + market impact) from hidden
		// HyperCore state, so it cannot be recomputed from EVM state. Sample it on a
		// grid scaled to the no-fee maximum input of each direction (gridMaxIn).
		for dir := range gridAmounts {
			if maxIn := gridMaxIn(dir, gr0, gr1, gfp01, gfp10, precision); !maxIn.IsZero() {
				gridAmounts[dir] = feeGridAmounts(maxIn)
			}
		}
	}

	// ── Phase 2: one multicall for the whole stored snapshot ───────────────────
	// Every mutable value is re-read together with the fee grid, so state and
	// curve come from ONE block (its Solidity block.number is stored). A single
	// reverting fee sample (e.g. transient HyperCore read failure) must not sink
	// the refresh: the curve is cut at the first failed sample per direction and
	// the simulator refuses quotes past the last surviving sample
	// (ErrFeeCurveIncomplete). But a failed required re-read, or a direction whose
	// whole grid failed, errors the refresh: never store a pool that quotes
	// nothing because of a transient failure.
	var (
		isPaused                     bool
		fairPrice0To1, fairPrice1To0 *big.Int
		liquidity                    struct {
			Token0Amount, Token1Amount *big.Int
		}
		feeData0To1, feeData1To0 struct {
			Data valantisstex.SwapFeeModuleData
		}
		feeResults [2][]struct {
			Data valantisstex.SwapFeeModuleData
		}
	)
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides)
	req.AddCall(&ethrpc.Call{
		ABI:    hyperAMMABI,
		Target: p.Address,
		Method: "paused",
	}, []any{&isPaused}).
		AddCall(&ethrpc.Call{
			ABI:    hyperAMMSwapFeeModuleABI,
			Target: swapFeeModuleAddr,
			Method: "fairPriceInScale18",
			Params: []any{true},
		}, []any{&fairPrice0To1}).
		AddCall(&ethrpc.Call{
			ABI:    hyperAMMSwapFeeModuleABI,
			Target: swapFeeModuleAddr,
			Method: "fairPriceInScale18",
			Params: []any{false},
		}, []any{&fairPrice1To0}).
		AddCall(&ethrpc.Call{
			ABI:    hyperAMMLensABI,
			Target: t.config.Lens,
			Method: "getAvailableLiquidity",
			Params: []any{common.HexToAddress(p.Address)},
		}, []any{&liquidity}).
		AddCall(&ethrpc.Call{
			ABI:    hyperAMMSwapFeeModuleABI,
			Target: swapFeeModuleAddr,
			Method: "getSwapFeeInBips",
			Params: []any{
				common.HexToAddress(p.Tokens[0].Address),
				valueobject.AddrZero,
				bignumber.ZeroBI,
				valueobject.AddrZero,
				[]byte{},
			},
		}, []any{&feeData0To1}).
		AddCall(&ethrpc.Call{
			ABI:    hyperAMMSwapFeeModuleABI,
			Target: swapFeeModuleAddr,
			Method: "getSwapFeeInBips",
			Params: []any{
				common.HexToAddress(p.Tokens[1].Address),
				valueobject.AddrZero,
				bignumber.ZeroBI,
				valueobject.AddrZero,
				[]byte{},
			},
		}, []any{&feeData1To0})
	const requiredCalls = 6
	for dir, amounts := range gridAmounts {
		feeResults[dir] = make([]struct {
			Data valantisstex.SwapFeeModuleData
		}, len(amounts))
		tokenIn := common.HexToAddress(p.Tokens[dir].Address)
		for i, amt := range amounts {
			req.AddCall(&ethrpc.Call{
				ABI:    hyperAMMSwapFeeModuleABI,
				Target: swapFeeModuleAddr,
				Method: "getSwapFeeInBips",
				Params: []any{tokenIn, valueobject.AddrZero, amt.ToBig(), valueobject.AddrZero, []byte{}},
			}, []any{&feeResults[dir][i]})
		}
	}
	tryResp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	// ethrpc returns no error with an empty Result when the node's reply has the
	// wrong number of entries; indexing it would panic.
	if len(tryResp.Result) != requiredCalls+len(gridAmounts[0])+len(gridAmounts[1]) {
		return p, errors.New("hyperamm: multicall returned the wrong number of results")
	}
	for _, ok := range tryResp.Result[:requiredCalls] {
		if !ok {
			return p, errors.New("hyperamm: required state re-read failed")
		}
	}

	fp01, err := stateU256(fairPrice0To1, "fairPrice0To1")
	if err != nil {
		return p, err
	}
	fp10, err := stateU256(fairPrice1To0, "fairPrice1To0")
	if err != nil {
		return p, err
	}
	r0, err := stateU256(liquidity.Token0Amount, "reserve0")
	if err != nil {
		return p, err
	}
	r1, err := stateU256(liquidity.Token1Amount, "reserve1")
	if err != nil {
		return p, err
	}
	fee01, fee10 := feeData0To1.Data.FeeInBips, feeData1To0.Data.FeeInBips
	if fee01 == nil || !fee01.IsUint64() || fee10 == nil || !fee10.IsUint64() {
		return p, errors.New("hyperamm: amount-0 fee re-read failed")
	}
	refFee01, refFee10 := fee01.Uint64(), fee10.Uint64()

	feeSamples := [2][]FeeSample{}
	if p.Tokens[0].Decimals != 0 && p.Tokens[1].Decimals != 0 {
		feeSamples = [2][]FeeSample{
			{{Amount: new(uint256.Int), FeeBps: refFee01}},
			{{Amount: new(uint256.Int), FeeBps: refFee10}},
		}
	}
	var feeCut [2]*uint256.Int
	success := tryResp.Result[requiredCalls:]
	for dir, amounts := range gridAmounts {
		for i, amt := range amounts {
			feeInBips := feeResults[dir][i].Data.FeeInBips
			// A successful 0-bps fee is a valid sample, not a failure.
			if !success[i] || feeInBips == nil || !feeInBips.IsUint64() {
				if i == 0 {
					return p, errors.Errorf("hyperamm: pool %s direction %d: every fee sample failed", p.Address, dir)
				}
				feeCut[dir] = amt
				logger.Warnf("hyperamm: pool %s direction %d: %d fee samples failed, curve cut at %s",
					p.Address, dir, len(amounts)-i, amt.Dec())
				break
			}
			feeSamples[dir] = append(feeSamples[dir], FeeSample{Amount: amt, FeeBps: feeInBips.Uint64()})
		}
		success = success[len(amounts):]
	}

	// Phase 2 may report more liquidity or a higher fair price than the grid-sizing
	// call did. When the last sample no longer reaches the 33/32 tail Phase 1 would
	// have sampled for the STORED maxIn, cut the curve right after the last sample
	// so larger quotes fail closed instead of clamping to the last sampled fee.
	for dir, samples := range feeSamples {
		if len(samples) == 0 || feeCut[dir] != nil {
			continue
		}
		maxIn := gridMaxIn(dir, r0, r1, fp01, fp10, precision)
		tail := feeGridFracs[len(feeGridFracs)-1]
		var top uint256.Int
		big256.MulDivDown(&top, maxIn, uint256.NewInt(tail[0]), uint256.NewInt(tail[1]))
		last := samples[len(samples)-1].Amount
		if last.Lt(&top) {
			cut := new(uint256.Int)
			if len(samples) > 1 {
				cut.AddUint64(last, 1)
			}
			feeCut[dir] = cut
			logger.Warnf("hyperamm: pool %s direction %d: state outgrew the fee grid, curve cut at %s",
				p.Address, dir, cut.Dec())
		}
	}

	extraBytes, err := json.Marshal(Extra{
		FairPriceFrom: [2]*uint256.Int{fp01, fp10},
		RefFeeFrom:    [2]uint64{refFee01, refFee10},
		FeeSamples:    feeSamples,
		FeeCutFrom:    feeCut,
		IsPaused:      isPaused,
	})
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = tryResp.BlockNumber.Uint64()
	p.Reserves = entity.PoolReserves{r0.Dec(), r1.Dec()}

	return p, nil
}

// gridMaxIn is the no-fee maximum input of one direction, the scale of its fee grid:
//
//	maxIn0 = reserve1 × fairPrice0To1 / precision   (token0 → token1)
//	maxIn1 = reserve0 × precision / fairPrice1To0   (token1 → token0)
func gridMaxIn(dir int, r0, r1, fp01, fp10, precision *uint256.Int) *uint256.Int {
	if dir == 0 {
		return big256.MulDivDown(new(uint256.Int), r1, fp01, precision)
	}
	if fp10.IsZero() {
		return new(uint256.Int)
	}
	return big256.MulDivDown(new(uint256.Int), r0, precision, fp10)
}

// stateU256 converts a required multicall read to uint256. A nil value means the
// call's return data failed to decode (TryBlockAndAggregate does not error on
// that when requireSuccess is false).
func stateU256(v *big.Int, name string) (*uint256.Int, error) {
	if v == nil {
		return nil, errors.Errorf("hyperamm: %s failed to decode", name)
	}
	u, overflow := uint256.FromBig(v)
	if overflow {
		return nil, errors.Errorf("hyperamm: %s overflows uint256", name)
	}
	return u, nil
}
