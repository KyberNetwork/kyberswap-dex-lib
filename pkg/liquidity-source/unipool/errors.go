package unipool

import (
	"errors"

	pkgerrors "github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var (
	ErrInvalidToken              = errors.New("invalid token")
	ErrInvalidReserve            = errors.New("invalid reserve")
	ErrInvalidAmountIn           = errors.New("invalid amount in")
	ErrInvalidAmountOut          = errors.New("invalid amount out")
	ErrInsufficientLiquidity     = errors.New("INSUFFICIENT_LIQUIDITY")
	ErrInsufficientSwapLiquidity = errors.New("INSUFFICIENT_SWAP_LIQUIDITY")
	ErrFeeExceedsMax             = errors.New("FEE_EXCEEDS_MAX")
	ErrExcessiveSpread           = errors.New("EXCESSIVE_SPREAD")

	// ErrInsufficientOutputAmount is an amountIn too small to buy 1 wei, which the pair reverts on
	// (UniPoolPairInvalidAmount): a larger swap may succeed.
	ErrInsufficientOutputAmount = pkgerrors.WithMessage(pool.ErrSwapAmountBelowMin, "INSUFFICIENT_OUTPUT_AMOUNT")

	// ErrInvalidK is UniPoolPairInvalidK: the executor's amountOut, priced on the one-pass liquidation preview,
	// breaks the constant product on the reserves a cascading liquidation leaves.
	ErrInvalidK = errors.New("INVALID_K")
	// ErrLendingStateMissing is a pool tracked without its loan book: its swaps cannot be replayed.
	ErrLendingStateMissing = errors.New("lending state missing")
	// ErrInvalidLendingState is a loan book that the pair cannot hold.
	ErrInvalidLendingState = errors.New("invalid lending state")
	// ErrVaultPaused is a vault whose getYieldAccumulator reverts, as every vault call does once the vault is
	// upgraded to UniPoolPause: updateState calls it on every swap, so every swap reverts.
	ErrVaultPaused = errors.New("vault paused")
	// ErrInvalidConfig is a Config without a well-formed factory address, or a lister without a positive page.
	ErrInvalidConfig = errors.New("invalid config")
	// ErrInvalidPair is a factory index below getAllPairsLength that returned no pair.
	ErrInvalidPair = errors.New("invalid pair")
	// The reverts of UniPoolVault.withdrawTick, TickMath and Aave a liquidation can hit.
	ErrVaultInvalidTick          = errors.New("UniPoolVaultInvalidTick")
	ErrVaultAssetIsPaused        = errors.New("UniPoolVaultAssetIsPaused")
	ErrVaultNoLiquidityIndex     = errors.New("UniPoolVaultNoLiquidityIndex")
	ErrTickMathInvalidPrice      = errors.New("TickMathInvalidPrice")
	ErrTickMathInvalidTick       = errors.New("TickMathInvalidTick")
	ErrAaveInsufficientBalance   = errors.New("aave: not enough balance")
	ErrAaveInsufficientLiquidity = errors.New("aave: not enough available liquidity")

	// errArithmetic is a checked operation of the pair, vault or Aave that reverts.
	errArithmetic = errors.New("arithmetic revert")
)
