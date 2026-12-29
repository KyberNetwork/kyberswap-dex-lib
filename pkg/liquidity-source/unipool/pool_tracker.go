package unipool

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	utileth "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

// aaveRefreshSeconds is how often a pool whose loans are collateralised on Aave is read again with no event: the
// Aave index the collateral grows with is projected exactly only until the next Aave action on that reserve.
const aaveRefreshSeconds = 60

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

// pool-service finds the schedule and the vault dependency by type assertion: a signature drift must not compile.
var (
	_ pool.IPoolTrackerWithSchedule     = (*PoolTracker)(nil)
	_ pool.IPoolTrackerWithDependencies = (*PoolTracker)(nil)
)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{config: config, ethrpcClient: ethrpcClient}, nil
}

var errTrackerCall = errors.New("unipool: tracker call failed")

// rpcState bundles the per-pool storage values we need from the pair, the vault and Aave.
//
// Why these and not previewReserves: we store the raw (un-interpolated) snapshot at
// lastUpdateTimestamp so the off-chain simulator can replay the virtual-reserve
// decay, the interest and Aave yield accrual and the liquidations in Go at quote time.
type rpcState struct {
	reserves              reservesABI
	virtualReserves       virtualReservesABI
	lastUpdateTimestamp   *uint256.Int
	priceDecay            *uint256.Int
	fees                  feesBpsABI
	totalBorrowed0        *uint256.Int
	totalBorrowed1        *uint256.Int
	swapPriceToleranceBps uint16
	lending               *Lending
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	start := time.Now()
	logger.WithFields(logger.Fields{"pool_id": p.Address}).Info("Started getting new pool state")

	// eth_blockNumber, not the multicall's block.number, which is the L1 block on Arbitrum: every read below is
	// pinned to it, storage reads included
	blockNumber, err := t.ethrpcClient.GetBlockNumber(ctx)
	if err != nil {
		return p, err
	}
	if p.BlockNumber > blockNumber {
		logger.WithFields(logger.Fields{
			"pool_id":           p.Address,
			"pool_block_number": p.BlockNumber,
			"data_block_number": blockNumber,
		}).Info("skip update: data block number is less than current pool block number")
		return p, nil
	}
	block := new(big.Int).SetUint64(blockNumber)
	staticExtra, err := t.staticExtra(ctx, p, block)
	if err != nil {
		return p, err
	}

	state, err := t.fetchState(ctx, p, staticExtra, block)
	if err != nil {
		return p, err
	}
	if err := writePoolState(&p, state, staticExtra); err != nil {
		return p, err
	}
	p.BlockNumber = blockNumber
	p.Timestamp = time.Now().Unix()

	logger.WithFields(logger.Fields{
		"pool_id":     p.Address,
		"block":       blockNumber,
		"duration_ms": time.Since(start).Milliseconds(),
	}).Info("Finished getting new pool state")

	return p, nil
}

// writePoolState stores state in p: Extra, reserves and the StaticExtra with the vault and Aave pool.
func writePoolState(p *entity.Pool, state *rpcState, staticExtra StaticExtra) error {
	extra := Extra{
		Reserve0:              state.reserves.Reserve0,
		Reserve1:              state.reserves.Reserve1,
		VirtualReserve0In:     state.virtualReserves.VirtualReserve0In,
		VirtualReserve0Out:    state.virtualReserves.VirtualReserve0Out,
		VirtualReserve1In:     state.virtualReserves.VirtualReserve1In,
		VirtualReserve1Out:    state.virtualReserves.VirtualReserve1Out,
		LastUpdateTimestamp:   state.lastUpdateTimestamp.Uint64(),
		PriceDecay:            state.priceDecay.Uint64(),
		FeeLpBps:              state.fees.FeeLpBps,
		FeePoolBps:            state.fees.FeePoolBps,
		TotalBorrowed0:        state.totalBorrowed0,
		TotalBorrowed1:        state.totalBorrowed1,
		SwapPriceToleranceBps: state.swapPriceToleranceBps,
		Lending:               state.lending,
	}
	var previous Extra
	// the dependency is the vault, which the factory sets once: once registered, it stays registered
	if json.Unmarshal([]byte(p.Extra), &previous) == nil {
		extra.DependenciesStored = previous.DependenciesStored
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	staticBytes, err := json.Marshal(staticExtra)
	if err != nil {
		return err
	}
	paused := state.lending.VaultPaused
	reserve0 := swappableReserve(orZero(state.reserves.Reserve0), orZero(state.totalBorrowed0), paused)
	reserve1 := swappableReserve(orZero(state.reserves.Reserve1), orZero(state.totalBorrowed1), paused)
	p.Reserves = entity.PoolReserves{
		reserve0.Dec(),
		reserve1.Dec(),
	}
	p.Extra = string(extraBytes)
	p.StaticExtra = string(staticBytes)
	return nil
}

// staticExtra returns the pool's StaticExtra with the vault (factory.getVault()) and its Aave pool
// (vault.getAavePool()), reading them once, at block: the factory sets its vault once and the vault its pool at
// init.
func (t *PoolTracker) staticExtra(ctx context.Context, p entity.Pool, block *big.Int) (StaticExtra, error) {
	var static StaticExtra
	if p.StaticExtra != "" {
		if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
			return static, err
		}
	}
	if static.FactoryAddress == "" {
		static.FactoryAddress = t.config.FactoryAddress
	}
	if static.Vault != "" && static.AavePool != "" {
		return static, nil
	}
	var vault, aavePool common.Address
	if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block).AddCall(&ethrpc.Call{
		ABI: uniPoolFactoryABI, Target: static.FactoryAddress, Method: factoryMethodGetVault,
	}, []any{&vault}).Call(); err != nil {
		return static, err
	}
	if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block).AddCall(&ethrpc.Call{
		ABI: uniPoolVaultABI, Target: vault.Hex(), Method: vaultMethodGetAavePool,
	}, []any{&aavePool}).Call(); err != nil {
		return static, err
	}
	if vault == (common.Address{}) || aavePool == (common.Address{}) {
		return static, fmt.Errorf("%w: no vault or Aave pool for factory %s", errTrackerCall, static.FactoryAddress)
	}
	static.Vault, static.AavePool = hexutil.Encode(vault[:]), hexutil.Encode(aavePool[:])
	return static, nil
}

// --- ABI receivers of the lending reads ---

type interestParamsABI struct {
	ProtocolFeeBps         uint16
	OptimalPointBps        uint16
	InterestRateBaseBps    uint32
	InterestRateOptimalBps uint32
	InterestRateAddBps     uint32
}

type interestParamsBpsABI struct {
	ParamsToken0 interestParamsABI
	ParamsToken1 interestParamsABI
}

type totalLoansABI struct {
	TotalLoans0 *uint256.Int
	TotalLoans1 *uint256.Int
}

type tickDataABI struct {
	Data struct {
		Loans      *uint256.Int
		Amount     *uint256.Int
		Collateral *uint256.Int
	}
}

type assetDataABI struct {
	Data struct {
		TotalBalance *uint256.Int
		TotalShares  *uint256.Int
		IsIdle       bool
		ForceIdle    bool
	}
}

type aaveSupportABI struct {
	Status struct {
		Supported    bool
		Frozen       bool
		Paused       bool
		MigrateAsset bool
	}
}

type reserveDataABI struct {
	Data struct {
		Configuration struct {
			Data *uint256.Int
		}
		LiquidityIndex              *uint256.Int
		CurrentLiquidityRate        *uint256.Int
		VariableBorrowIndex         *uint256.Int
		CurrentVariableBorrowRate   *uint256.Int
		CurrentStableBorrowRate     *uint256.Int
		LastUpdateTimestamp         uint64
		Id                          uint16
		ATokenAddress               common.Address
		StableDebtTokenAddress      common.Address
		VariableDebtTokenAddress    common.Address
		InterestRateStrategyAddress common.Address
		AccruedToTreasury           *uint256.Int
		Unbacked                    *uint256.Int
		IsolationModeTotalDebt      *uint256.Int
	}
}

// pinnedCalls runs calls in multicalls pinned to block, each of which must answer: a call that reverts, or whose
// answer its ABI cannot decode (RequireSuccess makes ethrpc fail on it), fails the read, so that no receiver keeps
// its zero value and the pool keeps its last state.
func (t *PoolTracker) pinnedCalls(ctx context.Context, block *big.Int, calls []*ethrpc.Call, outputs [][]any) error {
	for from := 0; from < len(calls); from += maxCallsPerMulticall {
		to := min(from+maxCallsPerMulticall, len(calls))
		req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block).SetRequireSuccess(true)
		for i := from; i < to; i++ {
			req.AddCall(calls[i], outputs[i])
		}
		resp, err := req.TryAggregate()
		if err != nil {
			return err
		}
		if len(resp.Result) != to-from {
			return fmt.Errorf("%w: %d results for %d calls", errTrackerCall, len(resp.Result), to-from)
		}
		for i, ok := range resp.Result {
			if !ok {
				return fmt.Errorf("%w: %s.%s reverted", errTrackerCall, calls[from+i].Target, calls[from+i].Method)
			}
		}
	}
	return nil
}

// vaultReverts reads, at block, the vault's getYieldAccumulator of both tokens, which every swap calls in
// UniPoolPairState.updateState. It reports whether one of them reverts, as every vault call does
// once the vault is upgraded to UniPoolPause: every swap reverts then, which is the pool's state, not a failed
// read. An answer that does not decode fails the read.
func (t *PoolTracker) vaultReverts(ctx context.Context, block *big.Int, vault string,
	tokens [2]common.Address) (bool, error) {
	var yieldAcc [2]*uint256.Int
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
	for i, token := range tokens {
		req.AddCall(&ethrpc.Call{ABI: uniPoolVaultABI, Target: vault, Method: vaultMethodGetYieldAccumulator,
			Params: []any{token}}, []any{&yieldAcc[i]})
	}
	resp, err := req.TryAggregate()
	if err != nil {
		return false, err
	}
	if len(resp.Result) != len(tokens) {
		return false, fmt.Errorf("%w: %d results for %d calls", errTrackerCall, len(resp.Result), len(tokens))
	}
	for i, ok := range resp.Result {
		if !ok {
			return true, nil
		}
		if yieldAcc[i] == nil {
			return false, fmt.Errorf("%w: undecoded %s of %s", errTrackerCall, vaultMethodGetYieldAccumulator,
				tokens[i])
		}
	}
	return false, nil
}

// fetchState reads everything the simulator replays at block: the pair getters, the vault and Aave records of
// both tokens, the tick bitmaps (no getter: storage), then each populated tick's version, data and vault shares.
// Every read must answer, except the vault's when it reverts every swap: the vault records are then not read.
func (t *PoolTracker) fetchState(ctx context.Context, p entity.Pool, static StaticExtra,
	block *big.Int) (*rpcState, error) {
	if len(p.Tokens) != 2 {
		return nil, fmt.Errorf("%w: %d tokens", errTrackerCall, len(p.Tokens))
	}
	pairAddress := p.Address
	tokens := [2]common.Address{common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)}
	state := &rpcState{}

	paused, err := t.vaultReverts(ctx, block, static.Vault, tokens)
	if err != nil {
		return nil, err
	}

	// getVirtualReserves returns a single tuple. go-ethereum's abi.copyAtomic
	// (accounts/abi/argument.go:131-138) takes `dst.Field(0)` when the receiver
	// is a struct, so the tuple destination must be wrapped in a parent struct
	// with one field of the target type. Without this wrapper, the unpacker
	// silently fails with "cannot unmarshal struct in to *uint256.Int" and the VR
	// fields stay nil.
	var vrRecv struct{ Reserves virtualReservesABI }
	var (
		multiplier     [2]*uint256.Int
		params         interestParamsBpsABI
		borrowLimitBps uint16
		totalLoans     totalLoansABI
		lowestTick     [2]int16
		assetData      [2]assetDataABI
		aaveSupport    [2]aaveSupportABI
		reserveData    [2]reserveDataABI
		aaveLiquidity  [2]*uint256.Int
	)
	pairCall := func(method string) *ethrpc.Call {
		return &ethrpc.Call{ABI: uniPoolPairABI, Target: pairAddress, Method: method}
	}
	calls := []*ethrpc.Call{
		pairCall(pairMethodGetReserves), pairCall(pairMethodGetVirtualReserves),
		pairCall(pairMethodGetLastUpdateTimestamp), pairCall(pairMethodGetPriceDecay), pairCall(pairMethodGetFeesBps),
		pairCall(pairMethodGetTotalBorrowed0), pairCall(pairMethodGetTotalBorrowed1),
		pairCall(pairMethodGetSwapPriceToleranceBps), pairCall(pairMethodGetInterestMultiplier0),
		pairCall(pairMethodGetInterestMultiplier1), pairCall(pairMethodGetInterestParamsBps),
		pairCall(pairMethodGetBorrowLimitBps), pairCall(pairMethodGetTotalLoans), pairCall(pairMethodGetLowestTick0),
		pairCall(pairMethodGetLowestTick1),
	}
	outputs := [][]any{
		{&state.reserves}, {&vrRecv}, {&state.lastUpdateTimestamp}, {&state.priceDecay}, {&state.fees},
		{&state.totalBorrowed0}, {&state.totalBorrowed1}, {&state.swapPriceToleranceBps}, {&multiplier[0]},
		{&multiplier[1]}, {&params}, {&borrowLimitBps}, {&totalLoans}, {&lowestTick[0]}, {&lowestTick[1]},
	}
	if !paused {
		for i, token := range tokens {
			calls = append(calls,
				&ethrpc.Call{ABI: uniPoolVaultABI, Target: static.Vault, Method: vaultMethodGetAssetData,
					Params: []any{token}},
				&ethrpc.Call{ABI: uniPoolVaultABI, Target: static.Vault, Method: vaultMethodGetAaveTokenSupport,
					Params: []any{token}})
			outputs = append(outputs, []any{&assetData[i]}, []any{&aaveSupport[i]})
		}
	}
	for i, token := range tokens {
		calls = append(calls,
			&ethrpc.Call{ABI: aavePoolABI, Target: static.AavePool, Method: aaveMethodGetReserveData,
				Params: []any{token}},
			&ethrpc.Call{ABI: aavePoolABI, Target: static.AavePool, Method: aaveMethodGetVirtualUnderlying,
				Params: []any{token}})
		outputs = append(outputs, []any{&reserveData[i]}, []any{&aaveLiquidity[i]})
	}
	if err := t.pinnedCalls(ctx, block, calls, outputs); err != nil {
		return nil, err
	}
	lending := &Lending{BorrowLimitBps: borrowLimitBps, VaultPaused: paused}
	state.virtualReserves = vrRecv.Reserves

	for s, pp := range [2]interestParamsABI{params.ParamsToken0, params.ParamsToken1} {
		lending.Sides[s] = LendingSide{
			InterestMultiplier:     orZero(multiplier[s]),
			OptimalPointBps:        pp.OptimalPointBps,
			InterestRateBaseBps:    pp.InterestRateBaseBps,
			InterestRateOptimalBps: pp.InterestRateOptimalBps,
			InterestRateAddBps:     pp.InterestRateAddBps,
		}
	}
	lending.Sides[0].TotalLoans = orZero(totalLoans.TotalLoans0)
	lending.Sides[1].TotalLoans = orZero(totalLoans.TotalLoans1)
	var aTokens [2]common.Address
	for i := range tokens {
		rd := &reserveData[i].Data
		aTokens[i] = rd.ATokenAddress
		lending.Vault[i] = VaultAsset{
			TotalBalance:   orZero(assetData[i].Data.TotalBalance),
			TotalShares:    orZero(assetData[i].Data.TotalShares),
			IsIdle:         assetData[i].Data.IsIdle,
			AaveSupported:  aaveSupport[i].Status.Supported,
			AavePaused:     aaveSupport[i].Status.Paused,
			LiquidityIndex: orZero(rd.LiquidityIndex),
			LiquidityRate:  orZero(rd.CurrentLiquidityRate),
			AaveUpdatedAt:  rd.LastUpdateTimestamp,
			ScaledBalance:  new(uint256.Int),
			AaveLiquidity:  orZero(aaveLiquidity[i]),
		}
	}

	ticks, err := t.populatedTicks(ctx, pairAddress, block, lowestTick, lending)
	if err != nil {
		return nil, err
	}
	if err := t.readTicks(ctx, pairAddress, static, tokens, aTokens, block, ticks, lending); err != nil {
		return nil, err
	}
	state.lending = lending
	return state, nil
}

// orZero is v, or 0 for a value that was not read.
func orZero(v *uint256.Int) *uint256.Int {
	if v == nil {
		return new(uint256.Int)
	}
	return v
}

// pairSlot is the storage slot S + offset of the pair's main storage.
func pairSlot(offset uint64) *uint256.Int {
	return new(uint256.Int).Add(uint256.MustFromHex(pairStorageMain), uint256.NewInt(offset))
}

// bitmapIndex is UniPoolPairUtils.calcBitmapIndex: 0x7fff - tick, so that ascending ticks are descending indices.
func bitmapIndex(tick int) int { return 0x7fff - tick }

// minBitmapWord holds the index of MAX_TICK: no tick has a lower index.
var minBitmapWord = bitmapIndex(maxTick) >> 8

// populatedTicks reads the stored lowest tick of both sides and the tick bitmaps from the getter's lowest tick
// up to MAX_TICK (LibBitmap word w of side s at keccak256(abi.encode(w, S+18|28))), and returns the
// populated ticks of each side, ascending.
func (t *PoolTracker) populatedTicks(ctx context.Context, pairAddress string, block *big.Int,
	lowestPopulated [2]int16, lending *Lending) ([2][]int16, error) {
	var ticks [2][]int16
	reads := []utileth.StorageRead{
		{Slot: common.Hash(pairSlot(pairSlotTokenWord0).Bytes32())},
		{Slot: common.Hash(pairSlot(pairSlotTokenWord1).Bytes32())},
	}
	type wordRef struct{ side, word int }
	var refs []wordRef
	for s, bitmapSlot := range [2]uint64{pairSlotBitmap0, pairSlotBitmap1} {
		if lowestPopulated[s] == noTick {
			continue
		}
		if lowestPopulated[s] < minTick || lowestPopulated[s] > maxTick {
			return ticks, fmt.Errorf("%w: lowest tick %d", ErrInvalidLendingState, lowestPopulated[s])
		}
		slot := pairSlot(bitmapSlot).Bytes32()
		for w := minBitmapWord; w <= bitmapIndex(int(lowestPopulated[s]))>>8; w++ {
			key := uint256.NewInt(uint64(w)).Bytes32()
			reads = append(reads, utileth.StorageRead{Slot: crypto.Keccak256Hash(key[:], slot[:])})
			refs = append(refs, wordRef{s, w})
		}
	}
	if err := utileth.BatchGetStorageAtAtBlock(ctx, t.ethrpcClient.GetETHClient().Client(),
		common.HexToAddress(pairAddress), reads, block, utileth.DefaultBatchRetry); err != nil {
		return ticks, err
	}
	for s := range 2 {
		// TokenStorage word 0: tokenAddress (160) | loanFeeBps (16) | lowestTick (int16)
		word := new(uint256.Int).SetBytes32(reads[s].Result[:])
		lending.Sides[s].LowestTick = int16(word.Rsh(word, 176).Uint64())
	}
	for i, ref := range refs {
		word := new(uint256.Int).SetBytes32(reads[2+i].Result[:])
		for bit := range 256 {
			// LibBitmap: bit (index & 0xff) of word index >> 8
			if word[bit/64]>>(bit%64)&1 == 0 {
				continue
			}
			tick := 0x7fff - (ref.word<<8 | bit)
			if tick < minTick || tick > maxTick {
				return ticks, fmt.Errorf("%w: bitmap tick %d", ErrInvalidLendingState, tick)
			}
			ticks[ref.side] = append(ticks[ref.side], int16(tick))
		}
	}
	for s := range 2 {
		slices.Sort(ticks[s])
		if len(ticks[s]) > 0 && ticks[s][0] != lowestPopulated[s] {
			return ticks, fmt.Errorf("%w: side %d lowest tick %d, bitmap %d", ErrInvalidLendingState, s,
				lowestPopulated[s], ticks[s][0])
		}
	}
	return ticks, nil
}

// tickHash is UniPoolVaultUtils.calcTickHash: keccak256(abi.encode(int256 tick, uint256 version, asset, pair)).
func tickHash(tick int16, version *uint256.Int, asset, pair common.Address) common.Hash {
	var buf [128]byte
	t := setInt64(new(uint256.Int), int64(tick)).Bytes32()
	v := version.Bytes32()
	copy(buf[0:32], t[:])
	copy(buf[32:64], v[:])
	copy(buf[76:96], asset[:])
	copy(buf[108:128], pair[:])
	return crypto.Keccak256Hash(buf[:])
}

// readTicks reads the version of each populated tick, then its TickData and vault shares at that version, and
// the aToken scaled balance of the vault for each token Aave lists.
func (t *PoolTracker) readTicks(ctx context.Context, pairAddress string, static StaticExtra,
	tokens, aTokens [2]common.Address, block *big.Int, ticks [2][]int16, lending *Lending) error {
	pairAddr := common.HexToAddress(pairAddress)
	vault := common.HexToAddress(static.Vault)
	versions := [2][]*uint256.Int{make([]*uint256.Int, len(ticks[0])), make([]*uint256.Int, len(ticks[1]))}
	var calls []*ethrpc.Call
	var outputs [][]any
	for s := range 2 {
		for i, tick := range ticks[s] {
			calls = append(calls, &ethrpc.Call{ABI: uniPoolPairABI, Target: pairAddress,
				Method: pairMethodGetTickVersion, Params: []any{tick, s == 0}})
			outputs = append(outputs, []any{&versions[s][i]})
		}
	}
	nVersions := len(calls)
	scaled := [2]*uint256.Int{}
	for i, aToken := range aTokens {
		if aToken == (common.Address{}) {
			continue
		}
		calls = append(calls, &ethrpc.Call{ABI: aavePoolABI, Target: aToken.Hex(),
			Method: aTokenMethodScaledBalanceOf, Params: []any{vault}})
		outputs = append(outputs, []any{&scaled[i]})
	}
	if err := t.pinnedCalls(ctx, block, calls, outputs); err != nil {
		return err
	}
	for i := range scaled {
		// 0 for a token Aave does not list
		lending.Vault[i].ScaledBalance = orZero(scaled[i])
	}
	if nVersions == 0 {
		return nil
	}

	data := [2][]tickDataABI{make([]tickDataABI, len(ticks[0])), make([]tickDataABI, len(ticks[1]))}
	shares := [2][]*uint256.Int{make([]*uint256.Int, len(ticks[0])), make([]*uint256.Int, len(ticks[1]))}
	calls, outputs = calls[:0], outputs[:0]
	for s, method := range [2]string{pairMethodGetTickData0, pairMethodGetTickData1} {
		for i, tick := range ticks[s] {
			calls = append(calls, &ethrpc.Call{ABI: uniPoolPairABI, Target: pairAddress, Method: method,
				Params: []any{tick, versions[s][i]}})
			outputs = append(outputs, []any{&data[s][i]})
		}
	}
	if !lending.VaultPaused {
		for s := range 2 {
			// the loans of token s are collateralised in token 1-s
			for i, tick := range ticks[s] {
				calls = append(calls, &ethrpc.Call{ABI: uniPoolVaultABI, Target: static.Vault,
					Method: vaultMethodGetTickShares,
					Params: []any{tickHash(tick, versions[s][i], tokens[1-s], pairAddr)}})
				outputs = append(outputs, []any{&shares[s][i]})
			}
		}
	}
	if err := t.pinnedCalls(ctx, block, calls, outputs); err != nil {
		return err
	}
	for s := range 2 {
		side := &lending.Sides[s]
		side.Ticks = make([]Tick, len(ticks[s]))
		for i, tick := range ticks[s] {
			// the shares are not read while the vault reverts: no swap runs then
			side.Ticks[i] = Tick{
				Tick:    tick,
				Version: orZero(versions[s][i]),
				Loans:   orZero(data[s][i].Data.Loans),
				Amount:  orZero(data[s][i].Data.Amount),
				Shares:  orZero(shares[s][i]),
			}
		}
	}
	return nil
}

// NextUpdateAt schedules a read every aaveRefreshSeconds while loans are collateralised in a token held on Aave
// (or about to move there): its yield accrues at the Aave reserve's current rate, which any Aave action on the
// reserve changes with no event of the pair or the vault.
func (t *PoolTracker) NextUpdateAt(p entity.Pool) int64 {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil || extra.Lending == nil {
		return p.Timestamp
	}
	for s, side := range extra.Lending.Sides {
		collateral := extra.Lending.Vault[1-s]
		if side.TotalLoans != nil && !side.TotalLoans.IsZero() && (!collateral.IsIdle || collateral.AaveSupported) {
			return p.Timestamp + aaveRefreshSeconds
		}
	}
	return 0
}

// GetDependencies returns the vault: it emits the events of the other pairs' deposits, withdrawals and
// liquidations of the same collateral, its migrations, and its upgrades (a pause), none of them on the pair.
func (t *PoolTracker) GetDependencies(_ context.Context, p entity.Pool) ([]string, bool, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, false, err
	}
	var static StaticExtra
	if p.StaticExtra != "" {
		if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
			return nil, false, err
		}
	}
	if static.Vault == "" {
		// not tracked yet: the first refresh reads the vault
		return nil, false, nil
	}
	return []string{strings.ToLower(static.Vault)}, extra.DependenciesStored, nil
}

func (t *PoolTracker) SetDependenciesStored(p *entity.Pool, stored bool) error {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return err
	}
	extra.DependenciesStored = stored
	b, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	p.Extra = string(b)
	return nil
}
