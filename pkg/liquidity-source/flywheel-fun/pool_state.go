package flywheelfun

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	v3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	v4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

var stateABI = mustABI(`[
 {"type":"function","name":"extsload","inputs":[{"type":"bytes32[]"}],"outputs":[{"type":"bytes32[]"}]},
 {"type":"function","name":"poolIds","inputs":[{"type":"address"}],"outputs":[{"type":"bytes32"}]},
 {"type":"function","name":"poolKey","inputs":[],"outputs":[{"type":"tuple","components":[{"name":"currency0","type":"address"},{"name":"currency1","type":"address"},{"name":"fee","type":"uint24"},{"name":"tickSpacing","type":"int24"},{"name":"hooks","type":"address"}]}]},
 {"type":"function","name":"slot0","inputs":[],"outputs":[{"type":"uint160","name":"sqrtPriceX96"},{"type":"int24","name":"tick"},{"type":"uint16","name":"observationIndex"},{"type":"uint16","name":"observationCardinality"},{"type":"uint16","name":"observationCardinalityNext"},{"type":"uint8","name":"feeProtocol"},{"type":"bool","name":"unlocked"}]},
 {"type":"function","name":"token0","inputs":[],"outputs":[{"type":"address"}]},
 {"type":"function","name":"token1","inputs":[],"outputs":[{"type":"address"}]}
]`)

func addSlot(slot common.Hash, n uint64) common.Hash {
	v := new(uint256.Int).SetBytes32(slot[:])
	return v.AddUint64(v, n).Bytes32()
}
func mappingSlot(key, slot common.Hash) common.Hash {
	return crypto.Keccak256Hash(key[:], slot[:])
}

// intKey is a signed mapping key, sign-extended to 32 bytes.
func intKey(v int) common.Hash {
	var key int256.Int
	key.SetInt64(int64(v))
	return (*uint256.Int)(&key).Bytes32()
}

// signed reads the low bits (a whole number of bytes) of x as a two's complement number.
func signed(x *uint256.Int, bits uint) *int256.Int {
	return (*int256.Int)(new(uint256.Int).ExtendSign(x, uint256.NewInt(uint64(bits/8-1))))
}
func (t *PoolTracker) loadSlots(ctx context.Context, slots []common.Hash, block *big.Int) ([]common.Hash, error) {
	var out []common.Hash
	if _, err := t.rpc.NewRequest().SetContext(ctx).SetBlockNumber(block).AddCall(&ethrpc.Call{ABI: stateABI, Target: Manager, Method: "extsload", Params: []any{slots}}, []any{&out}).Aggregate(); err != nil {
		return nil, err
	}
	if len(out) != len(slots) {
		return nil, ErrState
	}
	return out, nil
}
func poolEntity(id string, key poolKey, block *big.Int, extra v3.Extra, fee uint32) (entity.Pool, error) {
	data, err := json.Marshal(extra)
	if err != nil {
		return entity.Pool{}, err
	}
	static, err := json.Marshal(v4.StaticExtra{Fee: key.Fee, TickSpacing: key.TickSpacing, HooksAddress: key.Hooks, IsNative: [2]bool{key.Currency0 == (common.Address{}), key.Currency1 == (common.Address{})}})
	if err != nil {
		return entity.Pool{}, err
	}
	r0, r1 := v4.EstimateReservesFromTicks(extra.SqrtPriceX96.ToBig(), extra.Ticks)
	return entity.Pool{Address: id, Exchange: v4.DexType, Type: v4.DexType, BlockNumber: block.Uint64(), SwapFee: float64(fee), Extra: string(data), StaticExtra: string(static), Tokens: []*entity.PoolToken{{Address: asset(key.Currency0), Swappable: true}, {Address: asset(key.Currency1), Swappable: true}}, Reserves: entity.PoolReserves{r0.String(), r1.String()}}, nil
}

// trackV4 reads the launch's canonical, hook-locked V4 market.
func (t *PoolTracker) trackV4(ctx context.Context, key poolKey, block *big.Int) (entity.Pool, [2]uint32, error) {
	var protocol [2]uint32
	id, err := keyID(key)
	if err != nil {
		return entity.Pool{}, protocol, err
	}
	if key.Hooks != common.HexToAddress(NativeHook) || key.Fee != 0x800000 || key.TickSpacing != 200 || key.Currency0 == (common.Address{}) {
		return entity.Pool{}, protocol, ErrState
	}
	root := mappingSlot(common.HexToHash(id), intKey(6))
	words, err := t.loadSlots(ctx, []common.Hash{root, addSlot(root, 3)}, block)
	if err != nil {
		return entity.Pool{}, protocol, err
	}
	slot := new(uint256.Int).SetBytes32(words[0][:])
	price := new(uint256.Int).SetBytes(words[0][12:]) // low 160 bits
	tick := signed(new(uint256.Int).Rsh(slot, 160), 24)
	packed := new(uint256.Int).Rsh(slot, 184).Uint64() & 0xffffff
	protocol = [2]uint32{uint32(packed & 4095), uint32(packed >> 12)}
	liquidity := new(uint256.Int).SetBytes(words[1][16:])
	if price.IsZero() || liquidity.IsZero() || protocol[0] > 1000 || protocol[1] > 1000 {
		return entity.Pool{}, protocol, ErrState
	}
	// The native hook pins one full-range position.
	indices := []int{-887200, 887200}
	slots := make([]common.Hash, len(indices))
	for i, ix := range indices {
		slots[i] = mappingSlot(intKey(ix), addSlot(root, 4))
	}
	ticks, err := t.loadSlots(ctx, slots, block)
	if err != nil {
		return entity.Pool{}, protocol, err
	}
	tickInt := int(tick.Int64())
	extra := v3.Extra{Liquidity: liquidity, SqrtPriceX96: price, Tick: &tickInt,
		TickSpacing: uint64(key.TickSpacing)}
	for i, w := range ticks {
		gross := new(uint256.Int).SetBytes(w[16:])
		net := signed(new(uint256.Int).SetBytes(w[:16]), 128)
		if gross.IsZero() {
			return entity.Pool{}, protocol, ErrState
		}
		extra.Ticks = append(extra.Ticks, v3.Tick{Index: indices[i], LiquidityGross: gross, LiquidityNet: net})
	}
	if !(*uint256.Int)(extra.Ticks[0].LiquidityNet).Eq(liquidity) ||
		!new(uint256.Int).Neg((*uint256.Int)(extra.Ticks[1].LiquidityNet)).Eq(liquidity) ||
		!extra.Ticks[0].LiquidityGross.Eq(extra.Liquidity) || !extra.Ticks[1].LiquidityGross.Eq(extra.Liquidity) {
		return entity.Pool{}, protocol, ErrState
	}
	// The native hook charges no LP fee.
	p, err := poolEntity(id, key, block, extra, protocol[0])
	return p, protocol, err
}

func (t *PoolTracker) canonical(ctx context.Context, token string, c CurveRPC, block *big.Int) (entity.Pool, [2]uint32, error) {
	var wrapped struct{ Key poolKey }
	var id common.Hash
	if c.Pool == (common.Address{}) || c.PositionTokenId == nil || c.PositionTokenId.IsZero() {
		return entity.Pool{}, [2]uint32{}, ErrState
	}
	_, err := t.rpc.NewRequest().SetContext(ctx).SetBlockNumber(block).
		AddCall(&ethrpc.Call{ABI: stateABI, Target: c.Pool.Hex(), Method: "poolKey"}, []any{&wrapped}).
		AddCall(&ethrpc.Call{ABI: stateABI, Target: Factory, Method: "poolIds", Params: []any{common.HexToAddress(token)}}, []any{&id}).Aggregate()
	if err != nil {
		return entity.Pool{}, [2]uint32{}, err
	}
	key := wrapped.Key
	computed, err := keyID(key)
	tokenAddr := common.HexToAddress(token)
	if err != nil || computed != id.Hex() ||
		(key.Currency0 != tokenAddr || key.Currency1 != c.QuoteAsset) &&
			(key.Currency1 != tokenAddr || key.Currency0 != c.QuoteAsset) {
		return entity.Pool{}, [2]uint32{}, ErrState
	}
	return t.trackV4(ctx, key, block)
}

type v3Slot struct {
	SqrtPriceX96                                                         *uint256.Int
	Tick                                                                 int32
	ObservationIndex, ObservationCardinality, ObservationCardinalityNext uint16
	FeeProtocol                                                          uint8
	Unlocked                                                             bool
}
