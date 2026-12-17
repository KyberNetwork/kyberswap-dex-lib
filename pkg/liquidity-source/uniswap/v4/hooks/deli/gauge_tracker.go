package deli

import (
	"context"
	"fmt"
	"math/big"
	"math/bits"
	"slices"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

// The gauges have no view of their ticks, so the states are read from storage.
const (
	// offsets in RangePool.State
	stateHeadOffset   = 1 // liquidity uint128 | tick int24 | lastUpdated uint64
	stateTicksOffset  = 2 // tick -> liquidityGross uint128 | liquidityNet int128
	stateBitmapOffset = 3

	// maxWords caps the bitmap words read per gauge, 256*tickSpacing ticks each. The whole range fits from tick
	// spacing 14 up; below, the words nearest to the pool's tick are read.
	maxWords = 512
	// storageBatch caps the reads of one JSON-RPC batch.
	storageBatch = 100
)

// gaugeLayout is where a gauge keeps its mappings by pool id.
type gaugeLayout struct {
	poolRewards uint64
	// rewardTokens is IncentiveGauge's poolTokenRegistry: its pokePool does nothing while the list is empty.
	// 0 is none.
	rewardTokens uint64
}

var (
	dailyEpochGaugeLayout = gaugeLayout{poolRewards: 8}
	incentiveGaugeLayout  = gaugeLayout{poolRewards: 5, rewardTokens: 13}

	// gaugeLayouts holds the gauges whose storage layout is known.
	gaugeLayouts = map[common.Address]gaugeLayout{
		common.HexToAddress("0x001e45067C5f1915E33271B4167f13a7A2855b05"): dailyEpochGaugeLayout,
		common.HexToAddress("0xd8Df4f5a4aE2db7EA724d1Ee451806167F01F0DC"): dailyEpochGaugeLayout,
		common.HexToAddress("0xb727a2171C2bCE984cf806115831FB79c7896A05"): incentiveGaugeLayout,
		common.HexToAddress("0x59d7bFF1934939A7cD11E029c051Ba9872469213"): incentiveGaugeLayout,
	}
)

// hookExtra is hX.
type hookExtra struct {
	Gauges gauges `json:"g"`
}

// Track reads the gauges' states. A failed read keeps the stored ones: it must not fail the pool's refresh.
// Storage reads do not see state overrides, so the stored states stay with those too, and without a block to pin
// the reads to.
func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	stored := json.RawMessage(param.HookExtra)
	if len(param.Overrides) > 0 || param.BlockNumber == nil {
		return stored, nil
	}
	states, err := readGauges(ctx, param)
	if err != nil {
		logger.WithFields(logger.Fields{"pool": param.Pool.Address, "error": err}).
			Warn("failed to read deli gauges")
		return stored, nil
	}
	if len(states) == 0 {
		return nil, nil
	}
	return json.Marshal(hookExtra{Gauges: states})
}

func readGauges(ctx context.Context, param *uniswapv4.HookParam) (gauges, error) {
	var pool struct {
		Tick        int `json:"tick"`
		TickSpacing int `json:"tickSpacing"`
	}
	if err := json.Unmarshal([]byte(param.Pool.Extra), &pool); err != nil {
		return nil, err
	} else if pool.TickSpacing <= 0 {
		return nil, fmt.Errorf("invalid tick spacing %d", pool.TickSpacing)
	}

	var addresses [2]common.Address
	req := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber)
	for i, method := range []string{"dailyEpochGauge", "incentiveGauge"} {
		req.AddCall(&ethrpc.Call{
			ABI:    deliHookABI,
			Target: hexutil.Encode(param.HookAddress[:]),
			Method: method,
		}, []any{&addresses[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	var states gauges
	for _, address := range addresses {
		layout, ok := gaugeLayouts[address]
		if !ok {
			continue // a gauge of unknown layout cannot be read: it is not simulated
		}
		state, err := readGauge(ctx, param, address, layout, pool.Tick, pool.TickSpacing)
		if err != nil {
			return nil, err
		} else if state != nil {
			states = append(states, *state)
		}
	}
	return states, nil
}

// readGauge returns nil for a gauge that ignores the pool.
func readGauge(ctx context.Context, param *uniswapv4.HookParam, gauge common.Address, layout gaugeLayout,
	poolTick, tickSpacing int) (*gaugeState, error) {
	poolId := common.HexToHash(param.Pool.Address)
	state := mappingSlot(poolId, uintKey(layout.poolRewards))

	firstWord, lastWord := floorDiv(v3Utils.MinTick, tickSpacing)>>8, (v3Utils.MaxTick/tickSpacing)>>8
	lo, hi := firstWord, lastWord
	if hi-lo+1 > maxWords {
		word := floorDiv(poolTick, tickSpacing) >> 8
		lo = min(max(firstWord, word-maxWords/2), lastWord-maxWords+1)
		hi = lo + maxWords - 1
	}

	slots := []common.Hash{addSlot(state, stateHeadOffset)}
	if layout.rewardTokens != 0 {
		slots = append(slots, mappingSlot(poolId, uintKey(layout.rewardTokens)))
	}
	head := len(slots)
	for w := lo; w <= hi; w++ {
		slots = append(slots, mappingSlot(intKey(w), addSlot(state, stateBitmapOffset)))
	}
	words, err := readStorage(ctx, param, gauge, slots)
	if err != nil {
		return nil, err
	}
	if layout.rewardTokens != 0 && words[1] == (common.Hash{}) {
		return nil, nil
	}

	res := &gaugeState{
		Liquidity: new(big.Int).SetBytes(words[0][16:]),
		Tick:      int(signed(words[0], 128, 24).Int64()),
		Fresh:     new(big.Int).SetBytes(words[0][5:13]).Sign() == 0,
	}
	if lo > firstWord {
		res.Lo = new((lo << 8) * tickSpacing)
	}
	if hi < lastWord {
		res.Hi = new(((hi + 1) << 8) * tickSpacing)
	}

	slots = slots[:0]
	for i, bitmap := range words[head:] {
		for limb, set := range new(uint256.Int).SetBytes(bitmap[:]) {
			for ; set != 0; set &= set - 1 {
				index := ((lo+i)<<8 + limb<<6 + bits.TrailingZeros64(set)) * tickSpacing
				res.Ticks = append(res.Ticks, gaugeTick{Index: index})
				slots = append(slots, mappingSlot(intKey(index), addSlot(state, stateTicksOffset)))
			}
		}
	}
	infos, err := readStorage(ctx, param, gauge, slots)
	if err != nil {
		return nil, err
	}
	for i := range res.Ticks {
		res.Ticks[i].Net = signed(infos[i], 128, 128)
	}
	return res, nil
}

func readStorage(ctx context.Context, param *uniswapv4.HookParam, address common.Address,
	slots []common.Hash) ([]common.Hash, error) {
	words := make([]common.Hash, 0, len(slots))
	for chunk := range slices.Chunk(slots, storageBatch) {
		reads := make([]eth.StorageRead, len(chunk))
		for i, slot := range chunk {
			reads[i].Slot = slot
		}
		if err := eth.BatchGetStorageAtAtBlock(ctx, param.RpcClient.GetETHClient().Client(), address, reads,
			param.BlockNumber, eth.DefaultBatchRetry); err != nil {
			return nil, err
		}
		for _, read := range reads {
			words = append(words, read.Result)
		}
	}
	return words, nil
}

func mappingSlot(key, slot common.Hash) common.Hash {
	return crypto.Keccak256Hash(key[:], slot[:])
}

func addSlot(slot common.Hash, offset uint64) common.Hash {
	v := new(uint256.Int).SetBytes(slot[:])
	return v.AddUint64(v, offset).Bytes32()
}

func uintKey(v uint64) common.Hash { return uint256.NewInt(v).Bytes32() }

// intKey is a signed mapping key, sign-extended to 32 bytes.
func intKey(v int) common.Hash {
	key := uint256.NewInt(uint64(max(v, -v)))
	if v < 0 {
		key.Neg(key)
	}
	return key.Bytes32()
}

// signed reads size bits of a word from bit shift up as a two's complement number.
func signed(word common.Hash, shift, size uint) *big.Int {
	v := new(big.Int).Rsh(word.Big(), shift)
	v.And(v, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), size), big.NewInt(1)))
	if v.Bit(int(size)-1) == 1 {
		v.Sub(v, new(big.Int).Lsh(big.NewInt(1), size))
	}
	return v
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}
