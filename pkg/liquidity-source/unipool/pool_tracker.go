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

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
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
	lastUpdateTimestamp   *big.Int
	priceDecay            *big.Int
	fees                  feesBpsABI
	totalBorrowed0        *big.Int
	totalBorrowed1        *big.Int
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

	staticExtra, err := t.staticExtra(ctx, p)
	if err != nil {
		return p, err
	}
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

	state, err := t.fetchState(ctx, p, staticExtra, new(big.Int).SetUint64(blockNumber))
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
	p.Reserves = entity.PoolReserves{
		state.reserves.Reserve0.String(),
		state.reserves.Reserve1.String(),
	}
	p.Extra = string(extraBytes)
	p.StaticExtra = string(staticBytes)
	return nil
}

// staticExtra returns the pool's StaticExtra with the vault (factory.getVault()) and its Aave pool
// (vault.getAavePool()), reading them once: the factory sets its vault once and the vault its pool at init.
func (t *PoolTracker) staticExtra(ctx context.Context, p entity.Pool) (StaticExtra, error) {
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
	if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: uniPoolFactoryABI, Target: static.FactoryAddress, Method: factoryMethodGetVault,
	}, []any{&vault}).Call(); err != nil {
		return static, err
	}
	if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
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
	TotalLoans0 *big.Int
	TotalLoans1 *big.Int
}

type tickDataABI struct {
	Data struct {
		Loans      *big.Int
		Amount     *big.Int
		Collateral *big.Int
	}
}

type assetDataABI struct {
	Data struct {
		TotalBalance *big.Int
		TotalShares  *big.Int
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
			Data *big.Int
		}
		LiquidityIndex              *big.Int
		CurrentLiquidityRate        *big.Int
		VariableBorrowIndex         *big.Int
		CurrentVariableBorrowRate   *big.Int
		CurrentStableBorrowRate     *big.Int
		LastUpdateTimestamp         *big.Int
		Id                          uint16
		ATokenAddress               common.Address
		StableDebtTokenAddress      common.Address
		VariableDebtTokenAddress    common.Address
		InterestRateStrategyAddress common.Address
		AccruedToTreasury           *big.Int
		Unbacked                    *big.Int
		IsolationModeTotalDebt      *big.Int
	}
}

// pinnedCalls runs calls in multicalls pinned to block and reports which succeeded.
func (t *PoolTracker) pinnedCalls(ctx context.Context, block *big.Int, calls []*ethrpc.Call,
	outputs [][]any) ([]bool, error) {
	ok := make([]bool, 0, len(calls))
	for from := 0; from < len(calls); from += maxCallsPerMulticall {
		to := min(from+maxCallsPerMulticall, len(calls))
		req := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
		for i := from; i < to; i++ {
			req.AddCall(calls[i], outputs[i])
		}
		resp, err := req.TryAggregate()
		if err != nil {
			return nil, err
		}
		if len(resp.Result) != to-from {
			return nil, fmt.Errorf("%w: %d results for %d calls", errTrackerCall, len(resp.Result), to-from)
		}
		ok = append(ok, resp.Result...)
	}
	return ok, nil
}

// requireAll fails unless every call in [from, to) succeeded.
func requireAll(ok []bool, from, to int, calls []*ethrpc.Call) error {
	for i := from; i < to; i++ {
		if !ok[i] {
			return fmt.Errorf("%w: %s.%s", errTrackerCall, calls[i].Target, calls[i].Method)
		}
	}
	return nil
}

// fetchState reads everything the simulator replays at block: the pair getters, the vault and Aave records of
// both tokens, the tick bitmaps (no getter: storage), then each populated tick's version, data and vault shares.
func (t *PoolTracker) fetchState(ctx context.Context, p entity.Pool, static StaticExtra,
	block *big.Int) (*rpcState, error) {
	if len(p.Tokens) != 2 {
		return nil, fmt.Errorf("%w: %d tokens", errTrackerCall, len(p.Tokens))
	}
	pairAddress := p.Address
	tokens := [2]common.Address{common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)}
	state := &rpcState{}

	// getVirtualReserves returns a single tuple. go-ethereum's abi.copyAtomic
	// (accounts/abi/argument.go:131-138) takes `dst.Field(0)` when the receiver
	// is a struct, so the tuple destination must be wrapped in a parent struct
	// with one field of the target type. Without this wrapper, the unpacker
	// silently fails with "cannot unmarshal struct in to *big.Int" and the VR
	// fields stay nil.
	var vrRecv struct{ Reserves virtualReservesABI }
	var (
		multiplier     [2]*big.Int
		params         interestParamsBpsABI
		borrowLimitBps uint16
		totalLoans     totalLoansABI
		lowestTick     [2]int16
		yieldAcc       [2]*big.Int
		assetData      [2]assetDataABI
		aaveSupport    [2]aaveSupportABI
		reserveData    [2]reserveDataABI
		aaveLiquidity  [2]*big.Int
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
	nPair := len(calls)
	// every swap calls getYieldAccumulator in updateState (UniPoolPairState.sol:315-316)
	for i, token := range tokens {
		calls = append(calls, &ethrpc.Call{ABI: uniPoolVaultABI, Target: static.Vault,
			Method: vaultMethodGetYieldAccumulator, Params: []any{token}})
		outputs = append(outputs, []any{&yieldAcc[i]})
	}
	nYield := len(calls)
	for i, token := range tokens {
		calls = append(calls,
			&ethrpc.Call{ABI: uniPoolVaultABI, Target: static.Vault, Method: vaultMethodGetAssetData,
				Params: []any{token}},
			&ethrpc.Call{ABI: uniPoolVaultABI, Target: static.Vault, Method: vaultMethodGetAaveTokenSupport,
				Params: []any{token}})
		outputs = append(outputs, []any{&assetData[i]}, []any{&aaveSupport[i]})
	}
	nVault := len(calls)
	for i, token := range tokens {
		calls = append(calls,
			&ethrpc.Call{ABI: aavePoolABI, Target: static.AavePool, Method: aaveMethodGetReserveData,
				Params: []any{token}},
			&ethrpc.Call{ABI: aavePoolABI, Target: static.AavePool, Method: aaveMethodGetVirtualUnderlying,
				Params: []any{token}})
		outputs = append(outputs, []any{&reserveData[i]}, []any{&aaveLiquidity[i]})
	}
	ok, err := t.pinnedCalls(ctx, block, calls, outputs)
	if err != nil {
		return nil, err
	}
	if err := requireAll(ok, 0, nPair, calls); err != nil {
		return nil, err
	}
	lending := &Lending{BorrowLimitBps: borrowLimitBps}
	// a paused vault (UUPS upgrade to UniPoolPause) has no function left: every swap reverts in updateState
	lending.VaultPaused = !ok[nPair] || !ok[nPair+1]
	if !lending.VaultPaused {
		if err := requireAll(ok, nYield, nVault, calls); err != nil {
			return nil, err
		}
	}
	if err := requireAll(ok, nVault, len(calls), calls); err != nil {
		return nil, err
	}
	state.virtualReserves = vrRecv.Reserves
	// a call that succeeded but did not decode leaves its receiver nil
	for _, v := range []*big.Int{state.reserves.Reserve0, state.reserves.Reserve1,
		state.virtualReserves.VirtualReserve0In, state.virtualReserves.VirtualReserve0Out,
		state.virtualReserves.VirtualReserve1In, state.virtualReserves.VirtualReserve1Out, state.lastUpdateTimestamp,
		state.priceDecay, state.totalBorrowed0, state.totalBorrowed1, multiplier[0], multiplier[1],
		totalLoans.TotalLoans0, totalLoans.TotalLoans1, reserveData[0].Data.LiquidityIndex,
		reserveData[1].Data.LiquidityIndex, aaveLiquidity[0], aaveLiquidity[1]} {
		if v == nil {
			return nil, fmt.Errorf("%w: undecoded result of %s", errTrackerCall, pairAddress)
		}
	}

	for s, pp := range [2]interestParamsABI{params.ParamsToken0, params.ParamsToken1} {
		lending.Sides[s] = LendingSide{
			InterestMultiplier:     bigToU256(multiplier[s]),
			OptimalPointBps:        pp.OptimalPointBps,
			InterestRateBaseBps:    pp.InterestRateBaseBps,
			InterestRateOptimalBps: pp.InterestRateOptimalBps,
			InterestRateAddBps:     pp.InterestRateAddBps,
		}
	}
	lending.Sides[0].TotalLoans = bigToU256(totalLoans.TotalLoans0)
	lending.Sides[1].TotalLoans = bigToU256(totalLoans.TotalLoans1)
	var aTokens [2]common.Address
	for i := range tokens {
		rd := &reserveData[i].Data
		aTokens[i] = rd.ATokenAddress
		lending.Vault[i] = VaultAsset{
			TotalBalance:   bigToU256(assetData[i].Data.TotalBalance),
			TotalShares:    bigToU256(assetData[i].Data.TotalShares),
			IsIdle:         assetData[i].Data.IsIdle,
			AaveSupported:  aaveSupport[i].Status.Supported,
			AavePaused:     aaveSupport[i].Status.Paused,
			LiquidityIndex: bigToU256(rd.LiquidityIndex),
			LiquidityRate:  bigToU256(rd.CurrentLiquidityRate),
			AaveUpdatedAt:  bigToU256(rd.LastUpdateTimestamp).Uint64(),
			ScaledBalance:  new(uint256.Int),
			AaveLiquidity:  bigToU256(aaveLiquidity[i]),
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

func bigToU256(v *big.Int) *uint256.Int {
	if v == nil {
		return new(uint256.Int)
	}
	return uint256.MustFromBig(v)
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
func tickHash(tick int16, version *big.Int, asset, pair common.Address) common.Hash {
	var buf [128]byte
	t := setInt64(new(uint256.Int), int64(tick)).Bytes32()
	v := uint256.MustFromBig(version).Bytes32()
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
	versions := [2][]*big.Int{make([]*big.Int, len(ticks[0])), make([]*big.Int, len(ticks[1]))}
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
	scaled := [2]*big.Int{}
	for i, aToken := range aTokens {
		if aToken == (common.Address{}) {
			continue
		}
		calls = append(calls, &ethrpc.Call{ABI: aavePoolABI, Target: aToken.Hex(),
			Method: aTokenMethodScaledBalanceOf, Params: []any{vault}})
		outputs = append(outputs, []any{&scaled[i]})
	}
	ok, err := t.pinnedCalls(ctx, block, calls, outputs)
	if err != nil {
		return err
	}
	if err := requireAll(ok, 0, len(calls), calls); err != nil {
		return err
	}
	for i := range scaled {
		if aTokens[i] != (common.Address{}) && scaled[i] == nil {
			return fmt.Errorf("%w: undecoded scaled balance of %s", errTrackerCall, aTokens[i])
		}
		lending.Vault[i].ScaledBalance = bigToU256(scaled[i])
	}
	if nVersions == 0 {
		return nil
	}
	for s := range versions {
		for i, v := range versions[s] {
			if v == nil {
				return fmt.Errorf("%w: undecoded version of tick %d", errTrackerCall, ticks[s][i])
			}
		}
	}

	data := [2][]tickDataABI{make([]tickDataABI, len(ticks[0])), make([]tickDataABI, len(ticks[1]))}
	shares := [2][]*big.Int{make([]*big.Int, len(ticks[0])), make([]*big.Int, len(ticks[1]))}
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
	if ok, err = t.pinnedCalls(ctx, block, calls, outputs); err != nil {
		return err
	}
	if err := requireAll(ok, 0, len(calls), calls); err != nil {
		return err
	}
	for s := range 2 {
		side := &lending.Sides[s]
		side.Ticks = make([]Tick, len(ticks[s]))
		for i, tick := range ticks[s] {
			if data[s][i].Data.Loans == nil || data[s][i].Data.Amount == nil ||
				!lending.VaultPaused && shares[s][i] == nil {
				return fmt.Errorf("%w: undecoded data of tick %d", errTrackerCall, tick)
			}
			side.Ticks[i] = Tick{
				Tick:    tick,
				Version: bigToU256(versions[s][i]),
				Loans:   bigToU256(data[s][i].Data.Loans),
				Amount:  bigToU256(data[s][i].Data.Amount),
				Shares:  bigToU256(shares[s][i]),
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
