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

	swapFeeModuleAddr := staticExtra.SwapFeeModule

	// ── Phase 1: paused state, fair prices, base fee, liquidity, amount-0 fees ──
	// No block pin: the fee module reads HyperCore L1 state through precompiles,
	// which revert on historical blocks (custom error 0x7ca69137). Each phase is
	// a single atomic multicall at the node's current block; the two phases can
	// land at most a block apart, far inside MaxAge.
	var (
		isPaused      bool
		fairPrice0To1 *big.Int
		fairPrice1To0 *big.Int
		baseFeeBpsRaw uint16
		liquidity     struct {
			Token0Amount, Token1Amount *big.Int
		}
		feeData0To1, feeData1To0 struct {
			Data valantisstex.SwapFeeModuleData
		}
	)
	resp, err := t.ethrpcClient.NewRequest().
		SetContext(ctx).
		SetOverrides(overrides).
		AddCall(&ethrpc.Call{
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
			ABI:    hyperAMMSwapFeeModuleABI,
			Target: swapFeeModuleAddr,
			Method: "baseFeeBps",
		}, []any{&baseFeeBpsRaw}).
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
		}, []any{&feeData1To0}).
		Aggregate()
	if err != nil {
		return p, err
	}

	fp01, overflow := uint256.FromBig(fairPrice0To1)
	if overflow {
		return p, errors.New("hyperamm: fairPrice0To1 overflows uint256")
	}
	fp10, overflow := uint256.FromBig(fairPrice1To0)
	if overflow {
		return p, errors.New("hyperamm: fairPrice1To0 overflows uint256")
	}
	r0, overflow := uint256.FromBig(liquidity.Token0Amount)
	if overflow {
		return p, errors.New("hyperamm: reserve0 overflows uint256")
	}
	r1, overflow := uint256.FromBig(liquidity.Token1Amount)
	if overflow {
		return p, errors.New("hyperamm: reserve1 overflows uint256")
	}

	fallback := uint64(baseFeeBpsRaw)
	refFee01 := resolveRefFee(feeData0To1.Data.FeeInBips, fallback)
	refFee10 := resolveRefFee(feeData1To0.Data.FeeInBips, fallback)

	// ── Phase 2: sample the amount-dependent fee curve ─────────────────────────
	// The fee grows with swap size (imbalance penalty + market impact) from hidden
	// HyperCore state, so it cannot be recomputed from EVM state. Sample it on a
	// grid scaled to the no-fee maximum input of each direction:
	//   maxIn0 = reserve1 × fairPrice0To1 / precision   (token0 → token1)
	//   maxIn1 = reserve0 × precision / fairPrice1To0   (token1 → token0)
	feeSamples := [2][]FeeSample{
		{{Amount: new(uint256.Int), FeeBps: refFee01}},
		{{Amount: new(uint256.Int), FeeBps: refFee10}},
	}
	var gridAmounts [2][]*uint256.Int
	if !fp01.IsZero() && !fp10.IsZero() {
		precision := big256.TenPow(18 + p.Tokens[1].Decimals - p.Tokens[0].Decimals)
		maxIn0 := big256.MulDivDown(new(uint256.Int), r1, fp01, precision)
		maxIn1 := big256.MulDivDown(new(uint256.Int), r0, precision, fp10)
		gridAmounts[0] = feeGridAmounts(maxIn0)
		gridAmounts[1] = feeGridAmounts(maxIn1)
	}

	total := len(gridAmounts[0]) + len(gridAmounts[1])
	if total > 0 {
		feeResults := make([]struct {
			Data valantisstex.SwapFeeModuleData
		}, total)
		req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides)
		for i, amt := range gridAmounts[0] {
			req.AddCall(&ethrpc.Call{
				ABI:    hyperAMMSwapFeeModuleABI,
				Target: swapFeeModuleAddr,
				Method: "getSwapFeeInBips",
				Params: []any{
					common.HexToAddress(p.Tokens[0].Address),
					valueobject.AddrZero,
					amt.ToBig(),
					valueobject.AddrZero,
					[]byte{},
				},
			}, []any{&feeResults[i]})
		}
		for i, amt := range gridAmounts[1] {
			req.AddCall(&ethrpc.Call{
				ABI:    hyperAMMSwapFeeModuleABI,
				Target: swapFeeModuleAddr,
				Method: "getSwapFeeInBips",
				Params: []any{
					common.HexToAddress(p.Tokens[1].Address),
					valueobject.AddrZero,
					amt.ToBig(),
					valueobject.AddrZero,
					[]byte{},
				},
			}, []any{&feeResults[len(gridAmounts[0])+i]})
		}
		// TryAggregate: a single reverting sample (e.g. transient HyperCore read
		// failure) must not sink the whole refresh. Failed calls leave FeeInBips
		// nil and are skipped; a direction left with no curve points fails closed.
		if _, err := req.TryAggregate(); err != nil {
			return p, err
		}
		for dir := 0; dir < 2; dir++ {
			offset := 0
			if dir == 1 {
				offset = len(gridAmounts[0])
			}
			survived := 0
			for i, amt := range gridAmounts[dir] {
				feeInBips := feeResults[offset+i].Data.FeeInBips
				if feeInBips == nil || feeInBips.Sign() <= 0 {
					continue
				}
				feeSamples[dir] = append(feeSamples[dir], FeeSample{
					Amount: amt,
					FeeBps: feeInBips.Uint64(),
				})
				survived++
			}
			if len(gridAmounts[dir]) > 0 && survived == 0 {
				return p, errors.Errorf("hyperamm: no fee sample survived for direction %d", dir)
			}
		}
	}

	extraBytes, err := json.Marshal(Extra{
		FairPriceFrom: [2]*uint256.Int{fp01, fp10},
		RefFeeFrom:    [2]uint64{refFee01, refFee10},
		FeeSamples:    feeSamples,
		IsPaused:      isPaused,
	})
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = resp.BlockNumber.Uint64()
	p.Reserves = entity.PoolReserves{
		liquidity.Token0Amount.String(),
		liquidity.Token1Amount.String(),
	}

	return p, nil
}

// resolveRefFee returns the fee from feeInBips if non-nil and non-zero,
// otherwise falls back to fallback (the pool's base fee).
func resolveRefFee(feeInBips *big.Int, fallback uint64) uint64 {
	if feeInBips != nil && feeInBips.Sign() > 0 {
		return feeInBips.Uint64()
	}
	return fallback
}
