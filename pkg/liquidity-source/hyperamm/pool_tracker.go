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
	hasDecimals := p.Tokens[0].Decimals != 0 && p.Tokens[1].Decimals != 0
	precision := big256.TenPow(18 + p.Tokens[1].Decimals - p.Tokens[0].Decimals)
	if hasDecimals {
		var (
			gridPrice0To1, gridPrice1To0 *big.Int
			gridLiquidity                availableLiquidity
		)
		if _, err := t.addStateCalls(t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides),
			p.Address, swapFeeModuleAddr, &gridPrice0To1, &gridPrice1To0, &gridLiquidity).Aggregate(); err != nil {
			return p, err
		}

		gfp01, gfp10, gr0, gr1, err := decodeState(gridPrice0To1, gridPrice1To0, &gridLiquidity)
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
		liquidity                    availableLiquidity
		feeAtZero                    [2]feeResult
		feeResults                   [2][]feeResult
	)
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides)
	req.AddCall(&ethrpc.Call{
		ABI:    hyperAMMABI,
		Target: p.Address,
		Method: "paused",
	}, []any{&isPaused})
	t.addStateCalls(req, p.Address, swapFeeModuleAddr, &fairPrice0To1, &fairPrice1To0, &liquidity)
	for dir := range feeAtZero {
		req.AddCall(feeCall(swapFeeModuleAddr, p.Tokens[dir].Address, bignumber.ZeroBI), []any{&feeAtZero[dir]})
	}
	const requiredCalls = 6
	for dir, amounts := range gridAmounts {
		feeResults[dir] = make([]feeResult, len(amounts))
		for i, amt := range amounts {
			req.AddCall(feeCall(swapFeeModuleAddr, p.Tokens[dir].Address, amt.ToBig()), []any{&feeResults[dir][i]})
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

	fp01, fp10, r0, r1, err := decodeState(fairPrice0To1, fairPrice1To0, &liquidity)
	if err != nil {
		return p, err
	}
	fee01, fee10 := feeAtZero[0].Data.FeeInBips, feeAtZero[1].Data.FeeInBips
	if fee01 == nil || !fee01.IsUint64() || fee10 == nil || !fee10.IsUint64() {
		return p, errors.New("hyperamm: amount-0 fee re-read failed")
	}
	refFee01, refFee10 := fee01.Uint64(), fee10.Uint64()

	feeSamples := [2][]FeeSample{}
	if hasDecimals {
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

// availableLiquidity is the return value of the lens getAvailableLiquidity call.
type availableLiquidity struct {
	Token0Amount, Token1Amount *big.Int
}

// feeResult is the return value of one getSwapFeeInBips call.
type feeResult struct {
	Data valantisstex.SwapFeeModuleData
}

// addStateCalls adds the fair price of both directions and the available liquidity to req.
func (t *PoolTracker) addStateCalls(req *ethrpc.Request, poolAddr, swapFeeModuleAddr string,
	price0To1, price1To0 **big.Int, liquidity *availableLiquidity) *ethrpc.Request {
	return req.
		AddCall(&ethrpc.Call{
			ABI:    hyperAMMSwapFeeModuleABI,
			Target: swapFeeModuleAddr,
			Method: "fairPriceInScale18",
			Params: []any{true},
		}, []any{price0To1}).
		AddCall(&ethrpc.Call{
			ABI:    hyperAMMSwapFeeModuleABI,
			Target: swapFeeModuleAddr,
			Method: "fairPriceInScale18",
			Params: []any{false},
		}, []any{price1To0}).
		AddCall(&ethrpc.Call{
			ABI:    hyperAMMLensABI,
			Target: t.config.Lens,
			Method: "getAvailableLiquidity",
			Params: []any{common.HexToAddress(poolAddr)},
		}, []any{liquidity})
}

// feeCall builds the getSwapFeeInBips call for amountIn of tokenIn.
func feeCall(swapFeeModuleAddr, tokenIn string, amountIn *big.Int) *ethrpc.Call {
	return &ethrpc.Call{
		ABI:    hyperAMMSwapFeeModuleABI,
		Target: swapFeeModuleAddr,
		Method: "getSwapFeeInBips",
		Params: []any{common.HexToAddress(tokenIn), valueobject.AddrZero, amountIn, valueobject.AddrZero, []byte{}},
	}
}

// decodeState converts the fair prices and the available liquidity read by addStateCalls to uint256.
func decodeState(price0To1, price1To0 *big.Int, liquidity *availableLiquidity) (fp01, fp10, r0, r1 *uint256.Int, err error) {
	if fp01, err = stateU256(price0To1, "fairPrice0To1"); err != nil {
		return
	}
	if fp10, err = stateU256(price1To0, "fairPrice1To0"); err != nil {
		return
	}
	if r0, err = stateU256(liquidity.Token0Amount, "reserve0"); err != nil {
		return
	}
	r1, err = stateU256(liquidity.Token1Amount, "reserve1")
	return
}
