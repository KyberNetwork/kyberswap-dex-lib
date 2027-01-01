package uniswapv4

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type BeforeSwapParams struct {
	// CalcOut=false is CalcAmountIn, which reverses exact-in (swaps are always executed exact-in).
	// Hooks must invert their exact-in fees then, NOT apply the contract's exact-out (amountSpecified > 0) branch.
	CalcOut         bool
	ZeroForOne      bool
	AmountSpecified *uint256.Int // CalcOut: amountIn; CalcIn: amountOut
	// SqrtPriceX96 is the pool's current sqrt price, before this swap. Read-only; copy it to keep it.
	SqrtPriceX96 *uint256.Int
	// Tick is the pool's current tick (slot0.tick), before this swap.
	Tick int
}

// Deltas are two's complement: a negative delta is the uint256 whose Sign() is negative.
type BeforeSwapResult struct {
	DeltaSpecified   *uint256.Int // CalcOut: in -= specified   ; CalcIn: out += specified
	DeltaUnspecified *uint256.Int // CalcOut: out -= unspecified; CalcIn: in += unspecified
	SwapFee          FeeAmount
	Gas              int64
	SwapInfo         any
}

func ValidateBeforeSwapResult(result *BeforeSwapResult) error {
	if result == nil {
		return ErrNilBeforeSwapResult
	} else if result.DeltaSpecified == nil {
		return ErrNilDeltaSpecified
	} else if result.DeltaUnspecified == nil {
		return ErrNilDeltaUnspecified
	}
	return nil
}

type AfterSwapResult struct {
	HookFee *uint256.Int // CalcOut: out -= hook fee; CalcIn: in += hook fee
	Gas     int64
}

func ValidateAfterSwapResult(result *AfterSwapResult) error {
	if result == nil {
		return errors.New("after swap result is nil")
	}

	if result.HookFee == nil {
		return errors.New("hook fee is nil")
	}

	return nil
}

type AfterSwapParams struct {
	*BeforeSwapParams
	AmountIn  *uint256.Int
	AmountOut *uint256.Int
	// RemainingAmountIn is the input the pool did not consume (a price limit or exhausted liquidity), CalcOut only;
	// nil when unknown. A hook that charged its fee on the full input reverts on a partial fill.
	RemainingAmountIn *uint256.Int
	// SqrtPriceX96After is the pool's sqrt price after this swap. Read-only; copy it to keep it.
	SqrtPriceX96After *uint256.Int
	// BeforeSwapResult is this quote's BeforeSwap result (nil if the hook has none), so a hook can pass
	// quote-scoped values to AfterSwap without writing its own state.
	BeforeSwapResult *BeforeSwapResult
	// Tick, NextTick are the pool's ticks before and after the swap. Only the pancake infinity cl simulator sets
	// them and TickSpacing.
	Tick, NextTick, TickSpacing int
}

type FeeAmount = uniswapv3.FeeAmount

const FeeMax = uniswapv3.FeeMax

// OverrideFeeFlag is LPFeeLibrary.OVERRIDE_FEE_FLAG. A BeforeSwapResult.SwapFee carrying it
// overrides the pool's LP fee even when the fee bits are 0. A SwapFee without the flag
// overrides only when it is non-zero.
const OverrideFeeFlag FeeAmount = 0x400000

// lpFeeOverride returns the LP fee a BeforeSwap SwapFee overrides the pool's with, if any.
func lpFeeOverride(swapFee FeeAmount) (FeeAmount, bool) {
	if swapFee&OverrideFeeFlag != 0 {
		return swapFee &^ OverrideFeeFlag, true
	}
	return swapFee, swapFee != 0
}

// CalculateSwapFee is ProtocolFeeLibrary.calculateSwapFee for a single direction's protocol fee:
// the protocol fee is taken first and the LP fee on the remainder.
func CalculateSwapFee(protocolFee, lpFee FeeAmount) FeeAmount {
	return protocolFee + lpFee - protocolFee*lpFee/1_000_000
}

// DirectionalFee is the swap fee of one direction: the LP fee (override when the hook returned one,
// else lpFee) combined with that direction's half of the packed protocolFee. PancakeSwap Infinity's
// CLPool.swap does the same.
func DirectionalFee(lpFee FeeAmount, protocolFee uint32, override FeeAmount, zeroForOne bool) (FeeAmount, error) {
	if fee, ok := lpFeeOverride(override); fee >= FeeMax {
		return 0, ErrInvalidFee
	} else if ok {
		lpFee = fee
	}
	if protocolFee := directionalProtocolFee(protocolFee, zeroForOne); protocolFee != 0 {
		return CalculateSwapFee(protocolFee, lpFee), nil
	}
	return lpFee, nil
}

// DirectionalSwapFee is the fee PoolManager.swap charges on a tracked pool in the given direction.
// SwapFee is the zeroForOne fee; oneForZero combines slot0's LP fee with the oneForZero protocol
// fee from Extra.pF. Without pF it is SwapFee in both directions.
func DirectionalSwapFee(p *entity.Pool, zeroForOne bool) FeeAmount {
	var extra struct {
		Fees uint64 `json:"pF"`
	}
	if zeroForOne || p.Extra == "" || json.Unmarshal([]byte(p.Extra), &extra) != nil || extra.Fees == 0 {
		return FeeAmount(p.SwapFee)
	}
	return CalculateSwapFee(directionalProtocolFee(uint32(extra.Fees&0xffffff), false), FeeAmount(extra.Fees>>24))
}

// directionalProtocolFee is ProtocolFeeLibrary.getZeroForOneFee / getOneForZeroFee.
func directionalProtocolFee(protocolFee uint32, zeroForOne bool) FeeAmount {
	if zeroForOne {
		return FeeAmount(protocolFee & _MASK12)
	}
	return FeeAmount(protocolFee >> 12 & _MASK12)
}

// HookOption represents different hook operation types
type HookOption int

const (
	AfterRemoveLiquidityReturnsDelta HookOption = iota
	AfterAddLiquidityReturnsDelta
	AfterSwapReturnsDelta
	BeforeSwapReturnsDelta
	AfterDonate
	BeforeDonate
	AfterSwap
	BeforeSwap
	AfterRemoveLiquidity
	BeforeRemoveLiquidity
	AfterAddLiquidity
	BeforeAddLiquidity
	AfterInitialize
	BeforeInitialize
)

// hasPermission checks if the address has permission for a specific hook option
func hasPermission(address common.Address, hookOption HookOption) bool {
	// Convert last 2 bytes of the address to int64
	addressInt := uint64(address[common.AddressLength-1]) | uint64(address[common.AddressLength-2])<<8
	// Check if the bit at hookOption index is set
	return (addressInt & (1 << hookOption)) != 0
}

// HasSwapPermissions checks if the address has swap-related permissions
// adapted from https://github.com/Uniswap/sdks/blob/62d162a3bb2f4b9b800bd617ab6d8ee913d447a1/sdks/v4-sdk/src/utils/hook.ts#L85
func HasSwapPermissions(address common.Address) bool {
	// This implicitly encapsulates swap delta permissions
	return hasPermission(address, BeforeSwap) || hasPermission(address, AfterSwap)
}

type Hook interface {
	GetExchange() string
	AllowEmptyTicks() bool
	GetReserves(context.Context, *HookParam) (entity.PoolReserves, error)
	Track(context.Context, *HookParam) (json.RawMessage, error)
	BeforeSwap(params *BeforeSwapParams) (*BeforeSwapResult, error)
	AfterSwap(params *AfterSwapParams) (*AfterSwapResult, error)
	CanBeforeSwap(address common.Address) bool
	CanAfterSwap(address common.Address) bool
	CloneState() Hook
	UpdateBalance(swapInfo any)
	GetHookData() []byte
}

// HookWithSchedule is an optional Hook method: the unix time the pool should be tracked
// again even with no event, or 0 for none.
type HookWithSchedule interface{ NextTrackAt(*HookParam) int64 }

// HookTracksActivity is an optional Hook marker: the hook's hX holds only chain state (no tracker
// clock or block), so when the tracker refresh changes Extra, SwapFee or Reserves the tracker bumps
// Pool.Timestamp and BlockNumber. Without it, a task-only refresh never counts as pool activity.
type HookTracksActivity interface{ TracksActivity() }

// HookWithLiveness is an optional Hook method for hooks whose simulator refuses a quote once the
// tracked state is too old (StaleCheck). The tracker stamps Extra "lv" with the time it last saw the
// state, at most once per interval while the state is unchanged. A quiet pool then keeps identical
// Extra bytes between stamps, so pool-service skips the save, and the hook needs no clock in hX.
// The interval must stay well below the hook's own max age.
type HookWithLiveness interface{ LivenessInterval() time.Duration }

type HookParam struct {
	Cfg         *Config
	RpcClient   *ethrpc.Client
	Pool        *entity.Pool
	HookExtra   HookExtra
	HookAddress common.Address
	BlockNumber *big.Int
	// TrackedAt is Extra "lv" (unix seconds) of the stored pool: the last stamp the tracker
	// wrote, or the one the simulator is built from. 0 while the pool has none.
	TrackedAt int64
	// Overrides carries eth_call state overrides (e.g. post-victim-tx prestate) so a hook's
	// Track/GetReserves RPC reads can be re-priced against pending-block state rather than the
	// latest on-chain state. Threaded through by PoolTracker.GetNewPoolStateWithOverrides; nil
	// in the normal-flow (GetNewPoolState) path.
	Overrides map[common.Address]gethclient.OverrideAccount
	// StaleCheck is pool.FactoryOpts.StaleCheck (set by route finding, not indexing): hooks that
	// price off a tracked quote may refuse to quote once that quote is too old.
	StaleCheck bool
	// QuoteAt is the unix time a hook should price at, set only while indexing (StaleCheck
	// false) from the pool snapshot timestamp. 0 means the hook uses the wall clock.
	QuoteAt int64
}

type HookExtra json.RawMessage

func (x HookExtra) Unmarshal(dest any) error {
	if len(x) == 0 {
		return ErrEmptyExtra
	}
	if x[0] == '"' { // backwards-compatibility
		var unescaped string
		if err := json.Unmarshal(x, &unescaped); err != nil {
			return err
		}
		return json.Unmarshal([]byte(unescaped), dest)
	}
	return json.Unmarshal(x, dest)
}

type HookFactory func(param *HookParam) Hook

var HookFactories = map[common.Address]HookFactory{}

// deniedHooks are never quoted, even by the fallback factory: GetHook reports them
// unsupported, so their swap-permission pools fail with shared.ErrUnsupportedHook.
var deniedHooks = map[common.Address]struct{}{
	// Few v2 shell hooks (ethereum)
	common.HexToAddress("0xbebc5239e446bc78b46654ad943b0fc19a31e088"): {},
	common.HexToAddress("0xb39aa0fea3d8940c1106059460934ccfb0212088"): {},
}

// fallbackHookFactory is called when a hook address is not in HookFactories.
// It is set by SetFallbackHookFactory (typically from the auto package init).
var fallbackHookFactory HookFactory

// SetFallbackHookFactory registers a factory that is used for any hook address
// not explicitly registered in HookFactories. Only one fallback can be active;
// subsequent calls replace the previous value.
// The factory should return nil for no-swap as well as unsupported hooks
func SetFallbackHookFactory(f HookFactory) bool {
	fallbackHookFactory = f
	return true
}

func RegisterHooks(hook Hook, addresses ...common.Address) bool {
	return RegisterHooksFactory(func(*HookParam) Hook {
		return hook
	}, addresses...)
}

func RegisterHooksFactory(factory HookFactory, addresses ...common.Address) bool {
	for _, address := range addresses {
		HookFactories[address] = factory
	}
	return true
}

func GetHook(hookAddress common.Address, param *HookParam) (hook Hook, ok bool) {
	if param == nil {
		param = &HookParam{}
	}
	param.HookAddress = hookAddress
	if _, denied := deniedHooks[hookAddress]; denied {
		return (*BaseHook)(nil), false
	}
	hookFactory, ok := HookFactories[hookAddress]
	if ok && hookFactory != nil {
		hook = hookFactory(param)
	} else if !ok && fallbackHookFactory != nil {
		hook = fallbackHookFactory(param)
		if ok = hook != nil; !ok {
			hook = (*BaseHook)(nil)
		}
	} else {
		hook = (*BaseHook)(nil)
	}
	return hook, ok
}

type BaseHook struct{ Exchange valueobject.Exchange }

func (h *BaseHook) GetExchange() string {
	if h != nil {
		return string(h.Exchange)
	}
	return DexType
}

func (h *BaseHook) AllowEmptyTicks() bool {
	return false
}

func (h *BaseHook) GetReserves(context.Context, *HookParam) (entity.PoolReserves, error) {
	return nil, nil
}

func (h *BaseHook) Track(context.Context, *HookParam) (json.RawMessage, error) {
	return nil, nil
}

func (h *BaseHook) BeforeSwap(_ *BeforeSwapParams) (*BeforeSwapResult, error) {
	return &BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int),
		DeltaUnspecified: new(uint256.Int),
	}, nil
}

func (h *BaseHook) AfterSwap(_ *AfterSwapParams) (*AfterSwapResult, error) {
	return &AfterSwapResult{
		HookFee: new(uint256.Int),
	}, nil
}

func (h *BaseHook) CanBeforeSwap(address common.Address) bool {
	return hasPermission(address, BeforeSwap)
}

func (h *BaseHook) CanAfterSwap(address common.Address) bool {
	return hasPermission(address, AfterSwap)
}

func (h *BaseHook) CloneState() Hook {
	return h
}

func (h *BaseHook) UpdateBalance(_ any) {}

var EmptyBytes = make([]byte, 0)

func (h *BaseHook) GetHookData() []byte {
	return EmptyBytes
}

// HookPriceLimitProvider supplies a hook's own sqrtPriceLimitX96 for a swap in the given direction,
// replacing the tick-derived one (e.g. a hook filling through liquidity it places in-swap, outside
// the tracked ticks). A nil result keeps the default.
type HookPriceLimitProvider interface {
	SqrtPriceLimit(zeroForOne bool) *uint256.Int
}

// HookPoolStateProvider supplies the complete post-swap state for hooks whose
// rebases or liquidity replacement cannot be represented by ordinary deltas.
// Called only after Hook.UpdateBalance; returned values must not alias the hook.
// This does not replace tick ranges; the provider must keep those unchanged.
type HookPoolStateProvider interface{ PoolState() HookPoolState }
type HookPoolState struct {
	Reserves     [2]*big.Int
	SqrtPriceX96 uint256.Int
	Liquidity    uint256.Int
	Tick         int
}
