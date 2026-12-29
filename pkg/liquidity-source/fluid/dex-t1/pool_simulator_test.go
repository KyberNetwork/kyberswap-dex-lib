package dexT1

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func testCalcReservesOutsideRange(geometricMeanPrice, priceAtRange, reserveX, reserveY *big.Int) (*big.Int, *big.Int) {
	// Calculate the three parts of the quadratic equation solution
	part1 := new(big.Int).Sub(priceAtRange, geometricMeanPrice)

	part2 := new(big.Int).Div(new(big.Int).Add(new(big.Int).Mul(geometricMeanPrice, reserveX), new(big.Int).Mul(reserveY, bI1e27)), new(big.Int).Mul(big.NewInt(2), part1))

	part3 := new(big.Int).Mul(reserveX, reserveY)

	var bI1e50, _ = new(big.Int).SetString("100000000000000000000000000000000000000000000000000", 10)
	// Handle potential overflow like in Solidity
	if part3.Cmp(bI1e50) < 0 {
		part3 = new(big.Int).Div(new(big.Int).Mul(part3, bI1e27), part1)
	} else {
		part3 = new(big.Int).Mul(new(big.Int).Div(part3, part1), bI1e27)
	}

	// Calculate xa (reserveXOutside)
	reserveXOutside := new(big.Int).Add(part2, new(big.Int).Sqrt(new(big.Int).Add(part3, new(big.Int).Mul(part2, part2))))

	// Calculate yb (reserveYOutside)
	reserveYOutside := new(big.Int).Div(new(big.Int).Mul(reserveXOutside, geometricMeanPrice), bI1e27)

	return reserveXOutside, reserveYOutside
}

// swapRoutingInLegacy adapts the pre-existing big.Int routing tests to the production uint256 core.
func swapRoutingInLegacy(t, x, y, x2, y2 *big.Int) *big.Int {
	tu, xu, yu, x2u, y2u := toU256(t), toU256(x), toU256(y), toU256(x2), toU256(y2)
	a, neg, ok := swapRoutingInU(&tu, &xu, &yu, &x2u, &y2u)
	if !ok {
		panic("routing overflow")
	}
	if neg {
		return new(big.Int).Neg(a.ToBig())
	}
	return a.ToBig()
}

// swapInLegacy adapts the pre-existing exact-in tests to the production swapInChain (no ChainState):
// the input is already 1e12-adjusted, so inDecimals is pinned to DexAmountsDecimals; feeFactor 1e6
// and revenueCut 1e8 make the per-leg fee and revenue scaling identities, matching the old core.
func swapInLegacy(swap0To1 bool, adjustedIn *big.Int, colReserves CollateralReserves, debtReserves DebtReserves,
	inDecimals, outDecimals int64, limits DexLimits, centerPrice *big.Int, syncTime int64) (*big.Int, error) {
	// Old fixtures use nil debt to mean "no payback cap"; production swapInChain clones reserves
	// (nil-unsafe) and caps payback only when debt is non-nil, so map nil to an unreachable cap.
	noCap := new(uint256.Int).Lsh(uint256.NewInt(1), 200)
	if debtReserves.Token0Debt == nil {
		debtReserves.Token0Debt = noCap
	}
	if debtReserves.Token1Debt == nil {
		debtReserves.Token1Debt = noCap
	}
	col, debt, lim := colReserves.Clone(), debtReserves.Clone(), limits.Clone()
	var cs *ChainState
	out, err := swapInChain(swap0To1, big256.FromBig(adjustedIn), &col, &debt, &lim, DexAmountsDecimals, outDecimals,
		big256.FromBig(centerPrice), syncTime, SixDecimals, EightDecimals, &cs, nil)
	if err != nil {
		return nil, err
	}
	return out.ToBig(), nil
}

func swapRoutingOutBig(t, x, y, x2, y2 *big.Int) *big.Int {
	a, ok := swapRoutingOut(big256.FromBig(t), big256.FromBig(x), big256.FromBig(y), big256.FromBig(x2), big256.FromBig(y2))
	if !ok {
		panic("routing overflow")
	}
	return a.ToBig()
}

func getAmountInBig(amountOut, iReserveIn, iReserveOut *big.Int) *big.Int {
	return getAmountIn(big256.FromBig(amountOut), big256.FromBig(iReserveIn), big256.FromBig(iReserveOut)).ToBig()
}

func swapOutBig(swap0To1 bool, amountOut *big.Int, colReserves CollateralReserves, debtReserves DebtReserves,
	inDecimals, outDecimals int64, limits DexLimits, centerPrice *big.Int, syncTime int64) (*big.Int, error) {
	in, err := swapOutAdjusted(swap0To1, big256.FromBig(amountOut), colReserves, debtReserves, inDecimals, outDecimals,
		limits, big256.FromBig(centerPrice), syncTime)
	if err != nil {
		return nil, err
	}
	return in.ToBig(), nil
}

// adjustedBig and unadjustedBig are toAdjustedAmount / fromAdjustedAmount on the big.Int test amounts.
func adjustedBig(amount *big.Int, decimals int64) *big.Int {
	return toAdjustedAmount(big256.FromBig(amount), decimals).ToBig()
}

func unadjustedBig(amount *big.Int, decimals int64) *big.Int {
	return fromAdjustedAmount(big256.FromBig(amount), decimals).ToBig()
}

func getApproxCenterPriceIn(amountToSwap *big.Int, swap0To1 bool, colReserves CollateralReserves, debtReserves DebtReserves) (*big.Int, error) {
	colPoolEnabled := colReserves.Token0RealReserves.Sign() > 0 &&
		colReserves.Token1RealReserves.Sign() > 0 &&
		colReserves.Token0ImaginaryReserves.Sign() > 0 &&
		colReserves.Token1ImaginaryReserves.Sign() > 0

	debtPoolEnabled := debtReserves.Token0RealReserves.Sign() > 0 &&
		debtReserves.Token1RealReserves.Sign() > 0 &&
		debtReserves.Token0ImaginaryReserves.Sign() > 0 &&
		debtReserves.Token1ImaginaryReserves.Sign() > 0

	var colIReserveIn, colIReserveOut, debtIReserveIn, debtIReserveOut *big.Int

	if swap0To1 {
		colIReserveIn = colReserves.Token0ImaginaryReserves.ToBig()
		colIReserveOut = colReserves.Token1ImaginaryReserves.ToBig()
		debtIReserveIn = debtReserves.Token0ImaginaryReserves.ToBig()
		debtIReserveOut = debtReserves.Token1ImaginaryReserves.ToBig()
	} else {
		colIReserveIn = colReserves.Token1ImaginaryReserves.ToBig()
		colIReserveOut = colReserves.Token0ImaginaryReserves.ToBig()
		debtIReserveIn = debtReserves.Token1ImaginaryReserves.ToBig()
		debtIReserveOut = debtReserves.Token0ImaginaryReserves.ToBig()
	}

	var a *big.Int
	if colPoolEnabled && debtPoolEnabled {
		a = swapRoutingInLegacy(amountToSwap, colIReserveOut, colIReserveIn, debtIReserveOut, debtIReserveIn)
	} else if debtPoolEnabled {
		a = big.NewInt(-1) // Route from debt pool
	} else if colPoolEnabled {
		a = new(big.Int).Add(amountToSwap, big.NewInt(1)) // Route from collateral pool
	} else {
		return nil, errors.New("No pools are enabled")
	}

	amountInCollateral := new(big.Int)
	amountInDebt := new(big.Int)

	if a.Sign() <= 0 {
		amountInDebt = amountToSwap
	} else if a.Cmp(amountToSwap) >= 0 {
		amountInCollateral = amountToSwap
	} else {
		amountInCollateral = a
		amountInDebt = new(big.Int).Sub(amountToSwap, a)
	}

	var price *big.Int
	if amountInCollateral.Cmp(amountInDebt) > 0 {
		if swap0To1 {
			price = new(big.Int).Div(new(big.Int).Mul(colIReserveOut, bI1e27), colIReserveIn)
		} else {
			price = new(big.Int).Div(new(big.Int).Mul(colIReserveIn, bI1e27), colIReserveOut)
		}
	} else {
		if swap0To1 {
			price = new(big.Int).Div(new(big.Int).Mul(debtIReserveOut, bI1e27), debtIReserveIn)
		} else {
			price = new(big.Int).Div(new(big.Int).Mul(debtIReserveIn, bI1e27), debtIReserveOut)
		}
	}

	return price, nil
}

func getApproxCenterPriceOut(amountOut *big.Int, swap0To1 bool, colReserves CollateralReserves, debtReserves DebtReserves) (*big.Int, error) {
	colPoolEnabled := colReserves.Token0RealReserves.Sign() > 0 &&
		colReserves.Token1RealReserves.Sign() > 0 &&
		colReserves.Token0ImaginaryReserves.Sign() > 0 &&
		colReserves.Token1ImaginaryReserves.Sign() > 0

	debtPoolEnabled := debtReserves.Token0RealReserves.Sign() > 0 &&
		debtReserves.Token1RealReserves.Sign() > 0 &&
		debtReserves.Token0ImaginaryReserves.Sign() > 0 &&
		debtReserves.Token1ImaginaryReserves.Sign() > 0

	var colIReserveIn, colIReserveOut, debtIReserveIn, debtIReserveOut *big.Int

	if swap0To1 {
		colIReserveIn = colReserves.Token0ImaginaryReserves.ToBig()
		colIReserveOut = colReserves.Token1ImaginaryReserves.ToBig()
		debtIReserveIn = debtReserves.Token0ImaginaryReserves.ToBig()
		debtIReserveOut = debtReserves.Token1ImaginaryReserves.ToBig()
	} else {
		colIReserveIn = colReserves.Token1ImaginaryReserves.ToBig()
		colIReserveOut = colReserves.Token0ImaginaryReserves.ToBig()
		debtIReserveIn = debtReserves.Token1ImaginaryReserves.ToBig()
		debtIReserveOut = debtReserves.Token0ImaginaryReserves.ToBig()
	}

	var a *big.Int
	if colPoolEnabled && debtPoolEnabled {
		a = swapRoutingOutBig(amountOut, colIReserveIn, colIReserveOut, debtIReserveIn, debtIReserveOut)
	} else if debtPoolEnabled {
		a = big.NewInt(-1) // Route from debt pool
	} else if colPoolEnabled {
		a = new(big.Int).Add(amountOut, big.NewInt(1)) // Route from collateral pool
	} else {
		return nil, errors.New("No pools are enabled")
	}

	amountInCollateral := new(big.Int)
	amountInDebt := new(big.Int)

	if a.Sign() <= 0 {
		amountInDebt = getAmountInBig(amountOut, debtIReserveIn, debtIReserveOut)
	} else if a.Cmp(amountOut) >= 0 {
		amountInCollateral = getAmountInBig(amountOut, colIReserveIn, colIReserveOut)
	} else {
		amountInCollateral = getAmountInBig(a, colIReserveIn, colIReserveOut)
		amountInDebt = getAmountInBig(new(big.Int).Sub(amountOut, a), debtIReserveIn, debtIReserveOut)
	}

	var price *big.Int
	if amountInCollateral.Cmp(amountInDebt) > 0 {
		if swap0To1 {
			price = new(big.Int).Div(new(big.Int).Mul(colIReserveOut, bI1e27), colIReserveIn)
		} else {
			price = new(big.Int).Div(new(big.Int).Mul(colIReserveIn, bI1e27), colIReserveOut)
		}
	} else {
		if swap0To1 {
			price = new(big.Int).Div(new(big.Int).Mul(debtIReserveOut, bI1e27), debtIReserveIn)
		} else {
			price = new(big.Int).Div(new(big.Int).Mul(debtIReserveIn, bI1e27), debtIReserveOut)
		}
	}

	return price, nil
}

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		poolSimulator     *PoolSimulator
		param             testutil.CalcAmountOutParams
		expectedAmountOut *big.Int
		expectedError     error
	}{
		{
			name: "it should return correct amount",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
					Exchange:    "fluid-dex-t1",
					Type:        "fluid-dex-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
					Reserves:    []uint256.Int{*big256.New("5264013433389911488"), *big256.New("2569095126840549696")},
					BlockNumber: 20836530,
				}},
				SwapFee: *big256.New("100"),
				CollateralReserves: CollateralReserves{
					Token0RealReserves:      big256.New("2169934539358"),
					Token1RealReserves:      big256.New("19563846299171"),
					Token0ImaginaryReserves: big256.New("62490032619260838"),
					Token1ImaginaryReserves: big256.New("73741038977020279"),
				},
				DebtReserves: DebtReserves{
					Token0Debt:              big256.New("16590678644536"),
					Token1Debt:              big256.New("2559733858855"),
					Token0RealReserves:      big256.New("2169108220421"),
					Token1RealReserves:      big256.New("19572550738602"),
					Token0ImaginaryReserves: big256.New("62511862774117387"),
					Token1ImaginaryReserves: big256.New("73766803277429176"),
				},
				DexLimits:      limitsWide(),
				CenterPrice:    uint256.NewInt(1),
				SyncTimestamp:  time.Now().Unix() - 10,
				Token0Decimals: 18,
				Token1Decimals: 18,
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("1000000000000000000"), // 1 wstETH
					Token:  "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
				},
				TokenOut: "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
			},
			// expected amount without fee see math_test.go 1180035404724000000
			// for resolver estimateSwapIn result at very similar reserves values (hardcoded reserves above taken some blocks before).
			// resolver says estimateSwapIn result should be 1179917367073000000
			// F1 applies the 0.01% fee per leg inside getAmountOut (not upfront) -> 1179917402127000000.
			expectedAmountOut: bignumber.NewBig("1179917402127000000"),
		},
		{
			name: "it should return correct amount for 0.5 wstETH",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
					Exchange:    "fluid-dex-t1",
					Type:        "fluid-dex-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
					Reserves:    []uint256.Int{*big256.New("5264013433389911488"), *big256.New("2569095126840549696")},
					BlockNumber: 20836530,
				}},
				SwapFee: *big256.New("100"),
				CollateralReserves: CollateralReserves{
					Token0RealReserves:      big256.New("2169934539358"),
					Token1RealReserves:      big256.New("19563846299171"),
					Token0ImaginaryReserves: big256.New("62490032619260838"),
					Token1ImaginaryReserves: big256.New("73741038977020279"),
				},
				DebtReserves: DebtReserves{
					Token0Debt:              big256.New("16590678644536"),
					Token1Debt:              big256.New("2559733858855"),
					Token0RealReserves:      big256.New("2169108220421"),
					Token1RealReserves:      big256.New("19572550738602"),
					Token0ImaginaryReserves: big256.New("62511862774117387"),
					Token1ImaginaryReserves: big256.New("73766803277429176"),
				},
				DexLimits:      limitsWide(),
				CenterPrice:    uint256.NewInt(1),
				SyncTimestamp:  time.Now().Unix() - 10,
				Token0Decimals: 18,
				Token1Decimals: 18,
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("500000000000000000"), // 0.5 wstETH
					Token:  "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
				},
				TokenOut: "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
			},
			// approximately expected:
			// 1179917402127000000 / 2 =
			//  589958701063500000
			expectedAmountOut: bignumber.NewBig("589961060628000000"),
		},
		{
			name: "it should return correct amount for 0.8 ETH",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
					Exchange:    "fluid-dex-t1",
					Type:        "fluid-dex-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
					Reserves:    []uint256.Int{*big256.New("5264013433389911488"), *big256.New("2569095126840549696")},
					BlockNumber: 20836530,
				}},
				SwapFee: *big256.New("100"),
				CollateralReserves: CollateralReserves{
					Token0RealReserves:      big256.New("2169934539358"),
					Token1RealReserves:      big256.New("19563846299171"),
					Token0ImaginaryReserves: big256.New("62490032619260838"),
					Token1ImaginaryReserves: big256.New("73741038977020279"),
				},
				DebtReserves: DebtReserves{
					Token0Debt:              big256.New("16590678644536"),
					Token1Debt:              big256.New("2559733858855"),
					Token0RealReserves:      big256.New("2169108220421"),
					Token1RealReserves:      big256.New("19572550738602"),
					Token0ImaginaryReserves: big256.New("62511862774117387"),
					Token1ImaginaryReserves: big256.New("73766803277429176"),
				},
				DexLimits:      limitsWide(),
				CenterPrice:    new(uint256.Int).Mul(uint256.NewInt(1.2e18), uint256.NewInt(1e9)),
				SyncTimestamp:  time.Now().Unix() - 10,
				Token0Decimals: 18,
				Token1Decimals: 18,
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("800000000000000000"), // 0.8 ETH
					Token:  "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
				},
				TokenOut: "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
			},
			// for approximate check expected value check:
			// if 1e18 wstETH from test above results in 1179917402127000000 ETH
			// then for 1 ETH we should get 0.847516951776864996 WSTETH
			// and following for 0.8 ETH 0.678013561421491997.
			expectedAmountOut: bignumber.NewBig("677868867150000000"),
		},
		{
			name: "it should return error for swap amount exceeding reserve",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
					Exchange:    "fluid-dex-t1",
					Type:        "fluid-dex-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
					Reserves:    []uint256.Int{*big256.New("18760613183894"), *big256.New("22123580158026")},
					BlockNumber: 20836530,
				}},
				SwapFee: *big256.New("100"),
				CollateralReserves: CollateralReserves{
					Token0RealReserves:      big256.New("2169934539358"),
					Token1RealReserves:      big256.New("19563846299171"),
					Token0ImaginaryReserves: big256.New("62490032619260838"),
					Token1ImaginaryReserves: big256.New("73741038977020279"),
				},
				DebtReserves: DebtReserves{
					Token0Debt:              big256.New("16590678644536"),
					Token1Debt:              big256.New("2559733858855"),
					Token0RealReserves:      big256.New("2169108220421"),
					Token1RealReserves:      big256.New("19572550738602"),
					Token0ImaginaryReserves: big256.New("62511862774117387"),
					Token1ImaginaryReserves: big256.New("73766803277429176"),
				},
				DexLimits:      limitsWide(),
				CenterPrice:    uint256.NewInt(1),
				SyncTimestamp:  time.Now().Unix() - 10,
				Token0Decimals: 18,
				Token1Decimals: 18,
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("30000000000000000000"), // Exceeds reserve
					Token:  "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
				},
				TokenOut: "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
			},
			expectedAmountOut: nil,
			expectedError:     ErrInsufficientReserve,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := testutil.LegacySim{IPoolSim: tc.poolSimulator}.CalcAmountOut(tc.param)

			if tc.expectedError != nil {
				assert.ErrorIs(t, err, tc.expectedError)
			} else {
				t.Logf("Expected Amount Out: %s", tc.expectedAmountOut.String())
				if result == nil {
					t.Log("Result is nil")
				} else {
					t.Logf("Result Amount: %s", result.TokenAmountOut.Amount.String())

				}

				if tc.expectedAmountOut != nil {
					assert.Zero(t, tc.expectedAmountOut.Cmp(result.TokenAmountOut.Amount))
				}

			}
		})
	}
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name             string
		poolSimulator    *PoolSimulator
		param            testutil.CalcAmountInParams
		expectedAmountIn *big.Int
		expectedError    error
	}{
		{
			name: "it should return correct amount",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
					Exchange:    "fluid-dex-t1",
					Type:        "fluid-dex-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
					Reserves:    []uint256.Int{*big256.New("5264013433389911488"), *big256.New("2569095126840549696")},
					BlockNumber: 20836530,
				}},
				SwapFee: *big256.New("100"),
				CollateralReserves: CollateralReserves{
					Token0RealReserves:      big256.New("2169934539358"),
					Token1RealReserves:      big256.New("19563846299171"),
					Token0ImaginaryReserves: big256.New("62490032619260838"),
					Token1ImaginaryReserves: big256.New("73741038977020279"),
				},
				DebtReserves: DebtReserves{
					Token0Debt:              big256.New("16590678644536"),
					Token1Debt:              big256.New("2559733858855"),
					Token0RealReserves:      big256.New("2169108220421"),
					Token1RealReserves:      big256.New("19572550738602"),
					Token0ImaginaryReserves: big256.New("62511862774117387"),
					Token1ImaginaryReserves: big256.New("73766803277429176"),
				},
				DexLimits:      limitsWide(),
				CenterPrice:    uint256.NewInt(1),
				SyncTimestamp:  time.Now().Unix() - 10,
				Token0Decimals: 18,
				Token1Decimals: 18,
			},
			param: testutil.CalcAmountInParams{
				TokenAmountOut: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("1179917402128000000"),
					Token:  "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
				},
				TokenIn: "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
			},
			// expected very close to 1000000000000000000
			expectedAmountIn: bignumber.NewBig("999999989997999800"),
		},
		{
			name: "it should return correct amount for 0.5 wstETH",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
					Exchange:    "fluid-dex-t1",
					Type:        "fluid-dex-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
					Reserves:    []uint256.Int{*big256.New("5264013433389911488"), *big256.New("2569095126840549696")},
					BlockNumber: 20836530,
				}},
				SwapFee: *big256.New("100"),
				CollateralReserves: CollateralReserves{
					Token0RealReserves:      big256.New("2169934539358"),
					Token1RealReserves:      big256.New("19563846299171"),
					Token0ImaginaryReserves: big256.New("62490032619260838"),
					Token1ImaginaryReserves: big256.New("73741038977020279"),
				},
				DebtReserves: DebtReserves{
					Token0Debt:              big256.New("16590678644536"),
					Token1Debt:              big256.New("2559733858855"),
					Token0RealReserves:      big256.New("2169108220421"),
					Token1RealReserves:      big256.New("19572550738602"),
					Token0ImaginaryReserves: big256.New("62511862774117387"),
					Token1ImaginaryReserves: big256.New("73766803277429176"),
				},
				DexLimits:      limitsWide(),
				CenterPrice:    uint256.NewInt(1),
				SyncTimestamp:  time.Now().Unix() - 10,
				Token0Decimals: 18,
				Token1Decimals: 18,
			},
			param: testutil.CalcAmountInParams{
				TokenAmountOut: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("589961060629000000"),
					Token:  "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
				},
				TokenIn: "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
			},
			// expected very close to 500000000000000000
			expectedAmountIn: bignumber.NewBig("499999994997999800"),
		},
		{
			name: "it should return correct amount for 0.8 ETH",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
					Exchange:    "fluid-dex-t1",
					Type:        "fluid-dex-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
					Reserves:    []uint256.Int{*big256.New("5264013433389911488"), *big256.New("2569095126840549696")},
					BlockNumber: 20836530,
				}},
				SwapFee: *big256.New("100"),
				CollateralReserves: CollateralReserves{
					Token0RealReserves:      big256.New("2169934539358"),
					Token1RealReserves:      big256.New("19563846299171"),
					Token0ImaginaryReserves: big256.New("62490032619260838"),
					Token1ImaginaryReserves: big256.New("73741038977020279"),
				},
				DebtReserves: DebtReserves{
					Token0Debt:              big256.New("16590678644536"),
					Token1Debt:              big256.New("2559733858855"),
					Token0RealReserves:      big256.New("2169108220421"),
					Token1RealReserves:      big256.New("19572550738602"),
					Token0ImaginaryReserves: big256.New("62511862774117387"),
					Token1ImaginaryReserves: big256.New("73766803277429176"),
				},
				DexLimits:      limitsWide(),
				CenterPrice:    new(uint256.Int).Mul(uint256.NewInt(1.2e18), uint256.NewInt(1e9)),
				SyncTimestamp:  time.Now().Unix() - 10,
				Token0Decimals: 18,
				Token1Decimals: 18,
			},
			param: testutil.CalcAmountInParams{
				TokenAmountOut: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("677868867152000000"),
					Token:  "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
				},
				TokenIn: "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
			},
			// expected very close to 800000000000000000
			expectedAmountIn: bignumber.NewBig("799999991997999800"),
		},
		{
			name: "it should return error for swap amount exceeding reserve",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
					Exchange:    "fluid-dex-t1",
					Type:        "fluid-dex-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
					Reserves:    []uint256.Int{*big256.New("8792764353113222"), *big256.New("10371036463574636")},
					BlockNumber: 20836530,
				}},
				SwapFee: *big256.New("100"),
				CollateralReserves: CollateralReserves{
					Token0RealReserves:      big256.New("2169934539358"),
					Token1RealReserves:      big256.New("19563846299171"),
					Token0ImaginaryReserves: big256.New("62490032619260838"),
					Token1ImaginaryReserves: big256.New("73741038977020279"),
				},
				DebtReserves: DebtReserves{
					Token0Debt:              big256.New("16590678644536"),
					Token1Debt:              big256.New("2559733858855"),
					Token0RealReserves:      big256.New("2169108220421"),
					Token1RealReserves:      big256.New("19572550738602"),
					Token0ImaginaryReserves: big256.New("62511862774117387"),
					Token1ImaginaryReserves: big256.New("73766803277429176"),
				},
				DexLimits:      limitsWide(),
				CenterPrice:    uint256.NewInt(1),
				SyncTimestamp:  time.Now().Unix() - 10,
				Token0Decimals: 18,
				Token1Decimals: 18,
			},
			param: testutil.CalcAmountInParams{
				TokenAmountOut: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("8792764353113223"), // exceeds reserve0 (= reserve0 + 1)
					Token:  "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
				},
				TokenIn: "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE",
			},
			expectedError: ErrInsufficientReserve,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := testutil.LegacySim{IPoolSim: tc.poolSimulator}.CalcAmountIn(tc.param)

			if tc.expectedError != nil {
				assert.ErrorIs(t, tc.expectedError, err)
			} else {
				t.Logf("Expected Amount In: %s", tc.expectedAmountIn.String())
				t.Logf("Result Amount: %s", result.TokenAmountIn.Amount.String())

				if tc.expectedAmountIn != nil {
					assert.Zero(t, tc.expectedAmountIn.Cmp(result.TokenAmountIn.Amount))
				}
			}
		})
	}
}

var limitExpandTight = big256.New("711907234052361388866")

func limitsTight() DexLimits {
	return DexLimits{
		WithdrawableToken0: TokenLimit{
			Available:      uint256.NewInt(456740438880263),
			ExpandsTo:      new(uint256.Int).Set(limitExpandTight),
			ExpandDuration: uint256.NewInt(600),
		},
		WithdrawableToken1: TokenLimit{
			Available:      uint256.NewInt(825179383432029),
			ExpandsTo:      new(uint256.Int).Set(limitExpandTight),
			ExpandDuration: uint256.NewInt(600),
		},
		BorrowableToken0: TokenLimit{
			Available:      uint256.NewInt(941825058374170),
			ExpandsTo:      new(uint256.Int).Set(limitExpandTight),
			ExpandDuration: uint256.NewInt(600),
		},
		BorrowableToken1: TokenLimit{
			Available:      uint256.NewInt(941825058374170),
			ExpandsTo:      new(uint256.Int).Set(limitExpandTight),
			ExpandDuration: uint256.NewInt(600),
		},
	}
}

var limitWide = big256.New("34242332879776515083099999")

func limitsWide() DexLimits {
	return DexLimits{
		WithdrawableToken0: TokenLimit{
			Available:      new(uint256.Int).Set(limitWide),
			ExpandsTo:      new(uint256.Int).Set(limitWide),
			ExpandDuration: new(uint256.Int),
		},
		WithdrawableToken1: TokenLimit{
			Available:      new(uint256.Int).Set(limitWide),
			ExpandsTo:      new(uint256.Int).Set(limitWide),
			ExpandDuration: uint256.NewInt(22),
		},
		BorrowableToken0: TokenLimit{
			Available:      new(uint256.Int).Set(limitWide),
			ExpandsTo:      new(uint256.Int).Set(limitWide),
			ExpandDuration: new(uint256.Int),
		},
		BorrowableToken1: TokenLimit{
			Available:      new(uint256.Int).Set(limitWide),
			ExpandsTo:      new(uint256.Int).Set(limitWide),
			ExpandDuration: uint256.NewInt(308),
		},
	}
}

func NewColReservesOne() CollateralReserves {
	return CollateralReserves{
		Token0RealReserves:      uint256.NewInt(20000000006000000),
		Token1RealReserves:      uint256.NewInt(20000000000500000),
		Token0ImaginaryReserves: uint256.NewInt(389736659726997981),
		Token1ImaginaryReserves: uint256.NewInt(389736659619871949),
	}
}

func NewColReservesEmpty() CollateralReserves {
	return CollateralReserves{
		Token0RealReserves:      new(uint256.Int),
		Token1RealReserves:      new(uint256.Int),
		Token0ImaginaryReserves: new(uint256.Int),
		Token1ImaginaryReserves: new(uint256.Int),
	}
}

func NewDebtReservesEmpty() DebtReserves {
	return DebtReserves{
		Token0RealReserves:      new(uint256.Int),
		Token1RealReserves:      new(uint256.Int),
		Token0ImaginaryReserves: new(uint256.Int),
		Token1ImaginaryReserves: new(uint256.Int),
	}
}

func NewDebtReservesOne() DebtReserves {
	return DebtReserves{
		Token0RealReserves:      uint256.NewInt(9486832995556050),
		Token1RealReserves:      uint256.NewInt(9486832993079885),
		Token0ImaginaryReserves: uint256.NewInt(184868330099560759),
		Token1ImaginaryReserves: uint256.NewInt(184868330048879109),
	}
}

func assertSwapInResult(t *testing.T, swap0To1 bool, amountIn *big.Int, colReserves CollateralReserves, debtReserves DebtReserves, expectedAmountIn string, expectedAmountOut string, inDecimals, outDecimals int64, limits DexLimits, syncTime int64) {
	price, _ := getApproxCenterPriceIn(amountIn, swap0To1, colReserves, debtReserves)
	outAmt, _ := swapInLegacy(swap0To1, adjustedBig(amountIn, inDecimals), colReserves, debtReserves, inDecimals, outDecimals, limits, price, syncTime)

	require.Equal(t, expectedAmountIn, amountIn.String())
	require.Equal(t, expectedAmountOut, outAmt.String())
}

func assertSwapOutResult(t *testing.T, swap0To1 bool, amountOut *big.Int, colReserves CollateralReserves, debtReserves DebtReserves, expectedAmountIn string, expectedAmountOut string, inDecimals, outDecimals int64, limits DexLimits, syncTime int64) {
	price, _ := getApproxCenterPriceOut(amountOut, swap0To1, colReserves, debtReserves)
	inAmt, _ := swapOutBig(swap0To1, adjustedBig(amountOut, outDecimals), colReserves, debtReserves, inDecimals, outDecimals, limits, price, syncTime)

	require.Equal(t, expectedAmountIn, unadjustedBig(inAmt, inDecimals).String())
	require.Equal(t, expectedAmountOut, amountOut.String())
}

func TestPoolSimulator_SwapIn(t *testing.T) {
	t.Parallel()
	t.Run("TestPoolSimulator_SwapIn", func(t *testing.T) {
		assertSwapInResult(t, true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), "1000000000000000", "998262697204710000000", 12, 18, limitsWide(), time.Now().Unix()-10)
		assertSwapInResult(t, true, big.NewInt(1e15), NewColReservesEmpty(), NewDebtReservesOne(), "1000000000000000", "994619847016724000000", 12, 18, limitsWide(), time.Now().Unix()-10)
		assertSwapInResult(t, true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesEmpty(), "1000000000000000", "997440731289905000000", 12, 18, limitsWide(), time.Now().Unix()-10)
		assertSwapInResult(t, false, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), "1000000000000000", "998262697752553000000", 12, 18, limitsWide(), time.Now().Unix()-10)
		assertSwapInResult(t, false, big.NewInt(1e15), NewColReservesEmpty(), NewDebtReservesOne(), "1000000000000000", "994619847560607000000", 12, 18, limitsWide(), time.Now().Unix()-10)
		assertSwapInResult(t, false, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesEmpty(), "1000000000000000", "997440731837532000000", 12, 18, limitsWide(), time.Now().Unix()-10)
	})
}

func TestPoolSimulator_SwapInLimits(t *testing.T) {
	t.Parallel()
	t.Run("TestPoolSimulator_SwapInLimits", func(t *testing.T) {
		// when limits hit
		price, _ := getApproxCenterPriceIn(big.NewInt(1e15), true, NewColReservesOne(), NewDebtReservesOne())
		outAmt, err := swapInLegacy(true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), 12, 18, limitsTight(), price, time.Now().Unix()-10)
		require.Nil(t, outAmt)
		// production checks limits in chain operate order: withdraw before borrow
		require.EqualError(t, err, ErrInsufficientWithdrawable.Error())

		// when expanded
		price, _ = getApproxCenterPriceIn(big.NewInt(1e15), true, NewColReservesOne(), NewDebtReservesOne())
		outAmt, _ = swapInLegacy(true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), 12, 18, limitsTight(), price, time.Now().Unix()-6000)
		require.Equal(t, "998262697204710000000", outAmt.String())

		// when price diff hit
		price, _ = getApproxCenterPriceIn(big.NewInt(3e16), true, NewColReservesOne(), NewDebtReservesOne())
		outAmt, err = swapInLegacy(true, big.NewInt(3e16), NewColReservesOne(), NewDebtReservesOne(), 12, 18, limitsWide(), price, time.Now().Unix()-10)
		require.Nil(t, outAmt)
		require.EqualError(t, err, ErrInsufficientMaxPrice.Error())

		// when reserves limt is hit
		price, _ = getApproxCenterPriceIn(big.NewInt(5e16), true, NewColReservesOne(), NewDebtReservesOne())
		outAmt, err = swapInLegacy(true, big.NewInt(5e16), NewColReservesOne(), NewDebtReservesOne(), 12, 18, limitsWide(), price, time.Now().Unix()-10)
		require.Nil(t, outAmt)
		require.EqualError(t, err, ErrInsufficientReserve.Error())
	})
}

func TestPoolSimulator_swapInLegacy(t *testing.T) {
	t.Parallel()
	t.Run("TestPoolSimulator_SwapInCompareEstimateIn", func(t *testing.T) {
		expectedAmountOut := "1180035404724000000"

		colReserves := CollateralReserves{
			Token0RealReserves:      uint256.NewInt(2169934539358),
			Token1RealReserves:      uint256.NewInt(19563846299171),
			Token0ImaginaryReserves: uint256.NewInt(62490032619260838),
			Token1ImaginaryReserves: uint256.NewInt(73741038977020279),
		}
		debtReserves := DebtReserves{
			Token0Debt:              uint256.NewInt(16590678644536),
			Token1Debt:              uint256.NewInt(2559733858855),
			Token0RealReserves:      uint256.NewInt(2169108220421),
			Token1RealReserves:      uint256.NewInt(19572550738602),
			Token0ImaginaryReserves: uint256.NewInt(62511862774117387),
			Token1ImaginaryReserves: uint256.NewInt(73766803277429176),
		}

		amountIn := big.NewInt(1e12)
		price, _ := getApproxCenterPriceIn(amountIn, true, colReserves, debtReserves)
		outAmt, _ := swapInLegacy(true, amountIn, colReserves, debtReserves, 12, 18, limitsWide(), price, time.Now().Unix()-10)

		require.Equal(t, expectedAmountOut, outAmt.String())
	})
}

func TestPoolSimulator_SwapOut(t *testing.T) {
	t.Parallel()
	t.Run("TestPoolSimulator_SwapOut", func(t *testing.T) {
		assertSwapOutResult(t, true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), "1001743360284199", "1000000000000000", 12, 12, limitsWide(), time.Now().Unix()-10)
		assertSwapOutResult(t, true, big.NewInt(1e15), NewColReservesEmpty(), NewDebtReservesOne(), "1005438674786548", "1000000000000000", 12, 12, limitsWide(), time.Now().Unix()-10)
		assertSwapOutResult(t, true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesEmpty(), "1002572435818386", "1000000000000000", 12, 12, limitsWide(), time.Now().Unix()-10)
		assertSwapOutResult(t, false, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), "1001743359733488", "1000000000000000", 12, 12, limitsWide(), time.Now().Unix()-10)
		assertSwapOutResult(t, false, big.NewInt(1e15), NewColReservesEmpty(), NewDebtReservesOne(), "1005438674233767", "1000000000000000", 12, 12, limitsWide(), time.Now().Unix()-10)
		assertSwapOutResult(t, false, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesEmpty(), "1002572435266527", "1000000000000000", 12, 12, limitsWide(), time.Now().Unix()-10)
	})
}

func TestPoolSimulator_SwapOutLimits(t *testing.T) {
	t.Parallel()
	t.Run("TestPoolSimulator_SwapInLimits", func(t *testing.T) {
		// when limits hit
		price, _ := getApproxCenterPriceOut(big.NewInt(1e15), true, NewColReservesOne(), NewDebtReservesOne())
		outAmt, err := swapOutBig(true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), 12, 18, limitsTight(), price, time.Now().Unix()-10)
		require.Nil(t, outAmt)
		require.EqualError(t, err, ErrInsufficientBorrowable.Error())

		// when expanded
		price, _ = getApproxCenterPriceOut(big.NewInt(1e15), true, NewColReservesOne(), NewDebtReservesOne())
		outAmt, _ = swapOutBig(true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), 12, 18, limitsTight(), price, time.Now().Unix()-6000)
		require.Equal(t, "1001743360284199", outAmt.String())

		// when price diff hit
		price, _ = getApproxCenterPriceOut(big.NewInt(2e16), true, NewColReservesOne(), NewDebtReservesOne())
		outAmt, err = swapOutBig(true, big.NewInt(2e16), NewColReservesOne(), NewDebtReservesOne(), 12, 18, limitsWide(), price, time.Now().Unix()-10)
		require.Nil(t, outAmt)
		require.EqualError(t, err, ErrInsufficientMaxPrice.Error())

		// when reserves limt is hit
		price, _ = getApproxCenterPriceOut(big.NewInt(3e16), true, NewColReservesOne(), NewDebtReservesOne())
		outAmt, err = swapOutBig(true, big.NewInt(3e16), NewColReservesOne(), NewDebtReservesOne(), 12, 18, limitsWide(), price, time.Now().Unix()-10)
		require.Nil(t, outAmt)
		require.EqualError(t, err, ErrInsufficientReserve.Error())
	})
}

func TestPoolSimulator_SwapInOut(t *testing.T) {
	t.Parallel()
	t.Run("TestPoolSimulator_SwapInOut", func(t *testing.T) {
		assertSwapInResult(t, true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), "1000000000000000", "998262697204710", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapOutResult(t, true, big.NewInt(998262697204710), NewColReservesOne(), NewDebtReservesOne(), "999999999999998", "998262697204710", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapInResult(t, false, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesOne(), "1000000000000000", "998262697752553", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapOutResult(t, false, big.NewInt(998262697752553), NewColReservesOne(), NewDebtReservesOne(), "999999999999998", "998262697752553", 12, 12, limitsWide(), time.Now().Unix()-10)
	})
}

func TestPoolSimulator_SwapInOutDebtEmpty(t *testing.T) {
	t.Parallel()
	t.Run("TestPoolSimulator_SwapInOutDebtEmpty", func(t *testing.T) {
		assertSwapInResult(t, true, big.NewInt(1e15), NewColReservesEmpty(), NewDebtReservesOne(), "1000000000000000", "994619847016724", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapOutResult(t, true, big.NewInt(994619847016724), NewColReservesEmpty(), NewDebtReservesOne(), "999999999999999", "994619847016724", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapInResult(t, false, big.NewInt(1e15), NewColReservesEmpty(), NewDebtReservesOne(), "1000000000000000", "994619847560607", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapOutResult(t, false, big.NewInt(994619847560607), NewColReservesEmpty(), NewDebtReservesOne(), "999999999999999", "994619847560607", 12, 12, limitsWide(), time.Now().Unix()-10)
	})

}

func TestPoolSimulator_SwapInOutColEmpty(t *testing.T) {
	t.Parallel()
	t.Run("TestPoolSimulator_SwapInOutColEmpty", func(t *testing.T) {
		assertSwapInResult(t, true, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesEmpty(), "1000000000000000", "997440731289905", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapOutResult(t, true, big.NewInt(997440731289905), NewColReservesOne(), NewDebtReservesEmpty(), "999999999999999", "997440731289905", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapInResult(t, false, big.NewInt(1e15), NewColReservesOne(), NewDebtReservesEmpty(), "1000000000000000", "997440731837532", 12, 12, limitsWide(), time.Now().Unix()-10)

		assertSwapOutResult(t, false, big.NewInt(997440731837532), NewColReservesOne(), NewDebtReservesEmpty(), "999999999999999", "997440731837532", 12, 12, limitsWide(), time.Now().Unix()-10)
	})
}

func NewVerifyRatioColReserves() CollateralReserves {
	return CollateralReserves{
		Token0RealReserves:      uint256.NewInt(2_000_000 * 1e6 * 1e6), // e.g. 2M USDC
		Token1RealReserves:      uint256.NewInt(15_000 * 1e6 * 1e6),    // e.g. 15 USDT
		Token0ImaginaryReserves: new(uint256.Int),
		Token1ImaginaryReserves: new(uint256.Int),
	}
}
func NewVerifyRatioDebtReserves() DebtReserves {
	return DebtReserves{
		Token0RealReserves:      uint256.NewInt(2_000_000 * 1e6 * 1e6), // e.g. 2M USDC
		Token1RealReserves:      uint256.NewInt(15_000 * 1e6 * 1e6),    // e.g. 15 USDT
		Token0ImaginaryReserves: new(uint256.Int),
		Token1ImaginaryReserves: new(uint256.Int),
	}
}
func TestSwapInVerifyReservesInRange(t *testing.T) {
	t.Parallel()
	t.Run("TestSwapInVerifyReservesInRange", func(t *testing.T) {
		decimals := int64(6)

		colReserves := NewVerifyRatioColReserves()
		debtReserves := NewVerifyRatioDebtReserves()

		// Ignore the boolean return value
		price, _ := new(big.Int).SetString("1000001000000000000000000000", 10)

		reserveXOutside, reserveYOutside := testCalcReservesOutsideRange(
			bI1e27,
			price,
			colReserves.Token0RealReserves.ToBig(),
			colReserves.Token1RealReserves.ToBig(),
		)
		colReserves.Token0ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveXOutside, colReserves.Token0RealReserves.ToBig()))
		colReserves.Token1ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveYOutside, colReserves.Token1RealReserves.ToBig()))
		reserveXOutside, reserveYOutside = testCalcReservesOutsideRange(
			bI1e27,
			price,
			debtReserves.Token0RealReserves.ToBig(),
			debtReserves.Token1RealReserves.ToBig(),
		)
		debtReserves.Token0ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveXOutside, debtReserves.Token0RealReserves.ToBig()))
		debtReserves.Token1ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveYOutside, debtReserves.Token1RealReserves.ToBig()))

		// expected required ratio:
		// token1Reserves must be > (token0Reserves * price) / (1e27 * MIN_SWAP_LIQUIDITY)
		// so 2M / 2e4, which is 100

		// Test for swap amount 14_905, revert should hit
		swapAmount := big.NewInt(14_905 * 1e6 * 1e6)
		price, _ = getApproxCenterPriceIn(swapAmount, true, colReserves, NewDebtReservesEmpty())
		result, _ := swapInLegacy(true, swapAmount, colReserves, NewDebtReservesEmpty(), decimals, decimals, limitsWide(), price, time.Now().Unix()-10)
		require.Nil(t, result, "FAIL: reserves ratio verification revert NOT hit for col reserves when swap amount %d", 14_905)
		price, _ = getApproxCenterPriceIn(swapAmount, true, NewColReservesEmpty(), debtReserves)
		result, _ = swapInLegacy(true, swapAmount, NewColReservesEmpty(), debtReserves, decimals, decimals, limitsWide(), price, time.Now().Unix()-10)
		require.Nil(t, result, "FAIL: reserves ratio verification revert NOT hit for debt reserves when swap amount %d", 14_905)

		// refresh reserves
		colReserves = NewVerifyRatioColReserves()
		debtReserves = NewVerifyRatioDebtReserves()
		reserveXOutside, reserveYOutside = testCalcReservesOutsideRange(
			bI1e27,
			price,
			colReserves.Token0RealReserves.ToBig(),
			colReserves.Token1RealReserves.ToBig(),
		)
		colReserves.Token0ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveXOutside, colReserves.Token0RealReserves.ToBig()))
		colReserves.Token1ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveYOutside, colReserves.Token1RealReserves.ToBig()))
		reserveXOutside, reserveYOutside = testCalcReservesOutsideRange(
			bI1e27,
			price,
			debtReserves.Token0RealReserves.ToBig(),
			debtReserves.Token1RealReserves.ToBig(),
		)
		debtReserves.Token0ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveXOutside, debtReserves.Token0RealReserves.ToBig()))
		debtReserves.Token1ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveYOutside, debtReserves.Token1RealReserves.ToBig()))

		// Test for swap amount 14_895, revert should NOT hit
		swapAmount = big.NewInt(14_895 * 1e6 * 1e6)
		err := error(nil)
		price, _ = getApproxCenterPriceIn(swapAmount, true, colReserves, NewDebtReservesEmpty())
		result, err = swapInLegacy(true, swapAmount, colReserves, NewDebtReservesEmpty(), decimals, decimals, limitsWide(), price, time.Now().Unix()-10)
		require.NoError(t, err, "Error during swapInLegacy for col reserves")
		require.NotNil(t, result, "FAIL: reserves ratio verification revert hit for col reserves when swap amount %d", 14_895)
		price, _ = getApproxCenterPriceIn(swapAmount, true, NewColReservesEmpty(), debtReserves)
		result, _ = swapInLegacy(true, swapAmount, NewColReservesEmpty(), debtReserves, decimals, decimals, limitsWide(), price, time.Now().Unix()-10)
		require.NotNil(t, result, "FAIL: reserves ratio verification revert hit for debt reserves when swap amount %d", 14_895)
	})
}

func NewVerifyRatioColReservesSwapOut() CollateralReserves {
	return CollateralReserves{
		Token0RealReserves:      uint256.NewInt(15_000 * 1e6 * 1e6),    // e.g. 15 USDT
		Token1RealReserves:      uint256.NewInt(2_000_000 * 1e6 * 1e6), // e.g. 2M USDC
		Token0ImaginaryReserves: new(uint256.Int),
		Token1ImaginaryReserves: new(uint256.Int),
	}
}
func NewVerifyRatioDebtReservesSwapOut() DebtReserves {
	return DebtReserves{
		Token0RealReserves:      uint256.NewInt(15_000 * 1e6 * 1e6),    // e.g. 15 USDT
		Token1RealReserves:      uint256.NewInt(2_000_000 * 1e6 * 1e6), // e.g. 2M USDC
		Token0ImaginaryReserves: new(uint256.Int),
		Token1ImaginaryReserves: new(uint256.Int),
	}
}

func TestSwapOutVerifyReservesInRange(t *testing.T) {
	t.Parallel()
	t.Run("TestSwapOutVerifyReservesInRange", func(t *testing.T) {
		decimals := int64(6)

		colReserves := NewVerifyRatioColReservesSwapOut()
		debtReserves := NewVerifyRatioDebtReservesSwapOut()

		// Ignore the boolean return value
		price, _ := new(big.Int).SetString("1000001000000000000000000000", 10)

		reserveXOutside, reserveYOutside := testCalcReservesOutsideRange(
			bI1e27,
			price,
			colReserves.Token0RealReserves.ToBig(),
			colReserves.Token1RealReserves.ToBig(),
		)
		colReserves.Token0ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveXOutside, colReserves.Token0RealReserves.ToBig()))
		colReserves.Token1ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveYOutside, colReserves.Token1RealReserves.ToBig()))
		reserveXOutside, reserveYOutside = testCalcReservesOutsideRange(
			bI1e27,
			price,
			debtReserves.Token0RealReserves.ToBig(),
			debtReserves.Token1RealReserves.ToBig(),
		)
		debtReserves.Token0ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveXOutside, debtReserves.Token0RealReserves.ToBig()))
		debtReserves.Token1ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveYOutside, debtReserves.Token1RealReserves.ToBig()))

		// expected required ratio:
		// token0Reserves >= (token1Reserves * 1e27) / (price * MIN_SWAP_LIQUIDITY)
		// so 2M / 0.85e4, which is 235.29 -> swap amount @~14_764

		// Test for swap amount 14_766, revert should hit
		swapAmount := big.NewInt(14_766 * 1e6 * 1e6)
		price, _ = getApproxCenterPriceOut(swapAmount, false, colReserves, NewDebtReservesEmpty())
		result, _ := swapOutBig(false, swapAmount, colReserves, NewDebtReservesEmpty(), decimals, decimals, limitsWide(), price, time.Now().Unix()-10)
		require.Nil(t, result, "FAIL: reserves ratio verification revert NOT hit for col reserves when swap amount %d", 14_766)
		price, _ = getApproxCenterPriceOut(swapAmount, false, NewColReservesEmpty(), debtReserves)
		result, _ = swapOutBig(false, swapAmount, NewColReservesEmpty(), debtReserves, decimals, decimals, limitsWide(), price, time.Now().Unix()-10)
		require.Nil(t, result, "FAIL: reserves ratio verification revert NOT hit for debt reserves when swap amount %d", 14_766)

		// refresh reserves
		colReserves = NewVerifyRatioColReservesSwapOut()
		debtReserves = NewVerifyRatioDebtReservesSwapOut()
		reserveXOutside, reserveYOutside = testCalcReservesOutsideRange(
			bI1e27,
			price,
			colReserves.Token0RealReserves.ToBig(),
			colReserves.Token1RealReserves.ToBig(),
		)
		colReserves.Token0ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveXOutside, colReserves.Token0RealReserves.ToBig()))
		colReserves.Token1ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveYOutside, colReserves.Token1RealReserves.ToBig()))
		reserveXOutside, reserveYOutside = testCalcReservesOutsideRange(
			bI1e27,
			price,
			debtReserves.Token0RealReserves.ToBig(),
			debtReserves.Token1RealReserves.ToBig(),
		)
		debtReserves.Token0ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveXOutside, debtReserves.Token0RealReserves.ToBig()))
		debtReserves.Token1ImaginaryReserves = big256.FromBig(new(big.Int).Add(reserveYOutside, debtReserves.Token1RealReserves.ToBig()))

		// Test for swap amount 14_762, revert should NOT hit
		swapAmount = big.NewInt(14_762 * 1e6 * 1e6)
		err := error(nil)
		price, _ = getApproxCenterPriceOut(swapAmount, false, colReserves, NewDebtReservesEmpty())
		result, err = swapOutBig(false, swapAmount, colReserves, NewDebtReservesEmpty(), decimals, decimals, limitsWide(), price, time.Now().Unix()-10)
		require.NoError(t, err, "Error during swapOutAdjusted for col reserves")
		require.NotNil(t, result, "FAIL: reserves ratio verification revert hit for col reserves when swap amount %d", 14_762)
		price, _ = getApproxCenterPriceOut(swapAmount, false, NewColReservesEmpty(), debtReserves)
		result, _ = swapOutBig(false, swapAmount, NewColReservesEmpty(), debtReserves, decimals, decimals, limitsWide(), price, time.Now().Unix()-10)
		require.NotNil(t, result, "FAIL: reserves ratio verification revert hit for debt reserves when swap amount %d", 14_762)
	})
}

func TestCloneState(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(`{
		"address": "0xb0960263e39c70c9b6e9ea2a382b18095264a364",
		"swapFee": 0.01,
		"exchange": "fluid-dex-t1",
		"type": "fluid-dex-t1",
		"reserves": ["925650467509030365000000","866923207330471395000000"],
		"tokens": [
			{"address": "0x4c9edd5852cd905f086c759e8383e09bff1e68b3","symbol": "USDe","decimals": 18,"swappable": true},
			{"address": "0xc139190f447e929f090edeb554d95abb8b18ac1c","symbol": "USDtb","decimals": 18,"swappable": true}
		],
		"extra": "{\"CollateralReserves\":{\"token0RealReserves\":925650467509030365,\"token1RealReserves\":866923207330471395,\"token0ImaginaryReserves\":716609929406203819794,\"token1ImaginaryReserves\":716551201949311867431},\"DebtReserves\":{\"token0Debt\":0,\"token1Debt\":0,\"token0RealReserves\":0,\"token1RealReserves\":0,\"token0ImaginaryReserves\":0,\"token1ImaginaryReserves\":0},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":925650467509030365001157,\"expandsTo\":925650467509030365001157,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":866923207330471395111400,\"expandsTo\":866923207330471395111400,\"expandDuration\":0},\"borrowableToken0\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0},\"borrowableToken1\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0}},\"CenterPrice\":999999999725139423651692544}",
		"staticExtra": "{\"dexReservesResolver\":\"0xC93876C0EEd99645DD53937b25433e311881A27C\",\"hasNative\":false}"
	}`), &ep))

	p, err := NewPoolSimulator(ep)
	require.NoError(t, err)

	testutil.TestCloneState(t, testutil.LegacySim{IPoolSim: p}, testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{
			Token:  "0x4c9edd5852cd905f086c759e8383e09bff1e68b3",
			Amount: new(big.Int).Mul(big.NewInt(1000), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)),
		},
		TokenOut: "0xc139190f447e929f090edeb554d95abb8b18ac1c",
	}, nil)
}

// wstETH/ETH pool with both the collateral and the debt pool enabled, so a swap is split over the two.
func newSplitRoutingPool() *PoolSimulator {
	return &PoolSimulator{
		Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
			Address:  "0x0B1a513ee24972DAEf112bC777a5610d4325C9e7",
			Exchange: "fluid-dex-t1",
			Type:     "fluid-dex-t1",
			Tokens:   []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"},
			Reserves: []uint256.Int{*big256.New("5264013433389911488"), *big256.New("2569095126840549696")},
		}},
		SwapFee: *big256.New("100"),
		CollateralReserves: CollateralReserves{
			Token0RealReserves:      big256.New("2169934539358"),
			Token1RealReserves:      big256.New("19563846299171"),
			Token0ImaginaryReserves: big256.New("62490032619260838"),
			Token1ImaginaryReserves: big256.New("73741038977020279"),
		},
		DebtReserves: DebtReserves{
			Token0Debt:              big256.New("16590678644536"),
			Token1Debt:              big256.New("2559733858855"),
			Token0RealReserves:      big256.New("2169108220421"),
			Token1RealReserves:      big256.New("19572550738602"),
			Token0ImaginaryReserves: big256.New("62511862774117387"),
			Token1ImaginaryReserves: big256.New("73766803277429176"),
		},
		DexLimits:      limitsWide(),
		CenterPrice:    uint256.NewInt(1),
		SyncTimestamp:  time.Now().Unix() - 10,
		Token0Decimals: 18,
		Token1Decimals: 18,
	}
}

func swapAndUpdate(t *testing.T, p *PoolSimulator, tokenIn, tokenOut, amount string) *big.Int {
	t.Helper()
	in := poolpkg.TokenAmount{Token: tokenIn, Amount: bignumber.NewBig(amount)}
	res, err := testutil.LegacySim{IPoolSim: p}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: in, TokenOut: tokenOut})
	require.NoError(t, err)
	testutil.LegacySim{IPoolSim: p}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
	return res.TokenAmountOut.Amount
}

// A swap routed through both pools adds to each pool only the part routed through it, so the second of two
// sequential swaps sees the same state as the tail of one merged swap: splitting a swap must not change its output.
func TestPoolSimulator_SwapInSplitOverBothPools(t *testing.T) {
	t.Parallel()
	p := newSplitRoutingPool()
	tokenIn, tokenOut := p.Info.Tokens[0], p.Info.Tokens[1]
	col0 := p.CollateralReserves.Token0RealReserves.ToBig()
	debt0 := p.DebtReserves.Token0RealReserves.ToBig()

	first := swapAndUpdate(t, p, tokenIn, tokenOut, "500000000000000000")
	colIn := new(big.Int).Sub(p.CollateralReserves.Token0RealReserves.ToBig(), col0)
	debtIn := new(big.Int).Sub(p.DebtReserves.Token0RealReserves.ToBig(), debt0)
	require.Positive(t, colIn.Sign(), "routed through the collateral pool")
	require.Positive(t, debtIn.Sign(), "routed through the debt pool")
	// 0.5 wstETH routed input in the 1e12 scale of the reserves: the two pools share it, not each get all of it.
	// F1 takes the swap fee from the output (inside getAmountOut); the deposited input is scaled by revenueCut
	// (1e8 = no cut in this synthetic fallback), so the full routed input lands in the reserves.
	require.Equal(t, "500000000000", new(big.Int).Add(colIn, debtIn).String())

	second := swapAndUpdate(t, p, tokenIn, tokenOut, "500000000000000000")
	merged := swapAndUpdate(t, newSplitRoutingPool(), tokenIn, tokenOut, "1000000000000000000")
	// F1 deposits the revenueCut-scaled input but takes the swap fee from the output, so the fee stays in
	// the pool and exact split-invariance no longer holds (the chain behaves identically). The merged and
	// split outputs agree to within 1 gwei.
	splitSum := new(big.Int).Add(first, second)
	gap := new(big.Int).Abs(new(big.Int).Sub(merged, splitSum))
	require.LessOrEqual(t, gap.Cmp(bignumber.NewBig("1000000000")), 0, "merged %s vs split %s", merged, splitSum)
}

// chainFixturePool is a tracked wstETH/WETH pool snapshot (block 26591537) including the raw Liquidity
// words in ChainState. chainScenarios holds outputs captured from a same-block anvil fork of that pool:
// single swaps in both directions, boundary last-success quotes, and multi-swap sequences whose steps
// all execute in ONE block. CalcAmountOut + UpdateBalance chained from the tracked state must reproduce
// every step to the wei, including which step reverts. This is F1 pricing (fee applied per leg inside
// getAmountOut); pre-F1 pricing (fee deducted from the input before routing) fails these assertions.
const chainFixturePool = `{"address":"0x0b1a513ee24972daef112bc777a5610d4325c9e7","swapFee":0.05,"timestamp":1796805023,"reserves":["396569015404314000000","377961458276750000000"],"tokens":[{"address":"0x5979d7b546e38e414f7e9822514be443a4800529","decimals":18,"swappable":true},{"address":"0x82af49447d8a07e3bd95bd0d56f35241523fbab1","decimals":18,"swappable":true}],"extra":"{\"CollateralReserves\":{\"token0RealReserves\":206400178018117,\"token1RealReserves\":196716669749590,\"token0ImaginaryReserves\":363323555769384428,\"token1ImaginaryReserves\":454146452946799971},\"DebtReserves\":{\"token0Debt\":145061217031954,\"token1Debt\":237841978517566,\"token0RealReserves\":190168837386197,\"token1RealReserves\":181244788527160,\"token0ImaginaryReserves\":334750097877876042,\"token1ImaginaryReserves\":418430256762258482},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":206400178018117255041,\"expandsTo\":206400178018117255041,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":196716669749590189909,\"expandsTo\":196716669749590189909,\"expandDuration\":0},\"borrowableToken0\":{\"available\":357890119831836535014,\"expandsTo\":357890119831836535014,\"expandDuration\":0},\"borrowableToken1\":{\"available\":396245661189954179416,\"expandsTo\":396245661189954179416,\"expandDuration\":0}},\"CenterPrice\":1251398161379955310000000000,\"chainState\":{\"rawSupply0\":206054833367084797952,\"rawSupply1\":189914045021032476672,\"rawBorrow0\":144149848926609760256,\"rawBorrow1\":224875584337151672320,\"supply0Interest\":true,\"supply1Interest\":true,\"borrow0Interest\":true,\"borrow1Interest\":true,\"supplyExPrice0\":1001675984229,\"supplyExPrice1\":1035819492591,\"borrowExPrice0\":1006322366011,\"borrowExPrice1\":1057660302334,\"geometricMean\":1250146761966549615251256034,\"upperRange\":1251399412779368089368089368,\"lowerRange\":1248895365057195399380000000,\"fee\":500,\"revenueCut\":99987500,\"colEnabled\":true,\"debtEnabled\":true,\"timestamp\":1796805023,\"userSupplyWord0\":356757922488823418013759759355560892581691567243548021008009835033,\"userSupplyWord1\":214012009079253052847091724730803077437041753100811152112096763417,\"userBorrowWord0\":66347100509113516443106371200472304142132664554944577334551532602071063,\"userBorrowWord1\":79503411736769619092538707894903028531995177700426316141008741017995289,\"configWord0\":904625697166532822707328212391721395438110473472505398146913455545424281608,\"configWord1\":48305359969467285784732706738155161939333387932230719373507,\"totalAmountsWord0\":5799422215222164317324397907738883871787229005749263698193,\"totalAmountsWord1\":3375831705628009841695363657975650069590019639224474596624,\"configs2Word0\":8000,\"configs2Word1\":0,\"maxUtilDex0\":10000,\"maxUtilDex1\":10000}}","staticExtra":"{\"dexResolvesResolver\":\"0x05bd8269a20c472b148246de20e6852091bf16ff\",\"hasNative\":true}","blockNumber":531665701}`

type chainStep struct {
	inWei       string
	dir1to0     bool
	chainOut    string
	chainRevert bool
}

type chainScenario struct {
	name         string
	steps        []chainStep
	maxOkWei     string
	maxOkOut     string
	maxOkDir1to0 bool
}

var chainScenarios = []chainScenario{
	{name: "single ETH->wstETH 1", steps: []chainStep{
		{inWei: "1000000000000000000", dir1to0: true, chainOut: "799613157036000000", chainRevert: false},
	}},
	{name: "single ETH->wstETH 100", steps: []chainStep{
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952249101408000000", chainRevert: false},
	}},
	{name: "single ETH->wstETH 500", steps: []chainStep{
		{inWei: "500000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
	}},
	{name: "boundary single ETH->wstETH", steps: []chainStep{},
		maxOkWei: "495172444000000000000", maxOkOut: "395722401314013000000", maxOkDir1to0: true},
	{name: "single wstETH->ETH 1", steps: []chainStep{
		{inWei: "1000000000000000000", dir1to0: false, chainOut: "1249351222569000000", chainRevert: false},
	}},
	{name: "single wstETH->ETH 100", steps: []chainStep{
		{inWei: "100000000000000000000", dir1to0: false, chainOut: "124917415496394000000", chainRevert: false},
	}},
	{name: "single wstETH->ETH 250", steps: []chainStep{
		{inWei: "250000000000000000000", dir1to0: false, chainOut: "312226491581791000000", chainRevert: false},
	}},
	{name: "boundary single wstETH->ETH", steps: []chainStep{},
		maxOkWei: "301845684000000000000", maxOkOut: "376948903806030000000", maxOkDir1to0: false},
	{name: "6x45 ETH", steps: []chainStep{
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35980778631963000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35977069016709000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35973359980979000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35969651524663000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35965943647651000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: true, chainOut: "35962236349832000000", chainRevert: false},
	}},
	{name: "6x120 ETH", steps: []chainStep{
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "95940501257069000000", chainRevert: false},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "95914128620234000000", chainRevert: false},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "95887766967554000000", chainRevert: false},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "95861416293632000000", chainRevert: false},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
		{inWei: "120000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
	}},
	{name: "boundary 6th after 5x100 ETH", steps: []chainStep{
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952249101408000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79933933502045000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79915624260070000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79897321372849000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
	},
		maxOkWei: "95250381000000000000", maxOkOut: "76085489199494000000", maxOkDir1to0: true},
	{name: "boundary 6th after 5x109 ETH", steps: []chainStep{
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87147053213804000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87125293128273000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87103541275265000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87081797651082000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "", chainRevert: true},
	},
		maxOkWei: "59257395000000000000", maxOkOut: "47332534640289000000", maxOkDir1to0: true},
	{name: "boundary 5th after 4x109 ETH", steps: []chainStep{
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87147053213804000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87125293128273000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87103541275265000000", chainRevert: false},
		{inWei: "109000000000000000000", dir1to0: true, chainOut: "87081797651082000000", chainRevert: false},
	},
		maxOkWei: "59257395000000000000", maxOkOut: "47332534640289000000", maxOkDir1to0: true},
	{name: "6x45 wstETH", steps: []chainStep{
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56217263384653000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56210018722024000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56202775474096000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56195533640540000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56188293221036000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56181054215269000000", chainRevert: false},
	}},
	{name: "boundary 6th after 5x45 wstETH", steps: []chainStep{
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56217263384653000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56210018722024000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56202775474096000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56195533640540000000", chainRevert: false},
		{inWei: "45000000000000000000", dir1to0: false, chainOut: "56188293221036000000", chainRevert: false},
	},
		maxOkWei: "76889523000000000000", maxOkOut: "95989718005793000000", maxOkDir1to0: false},
	{name: "alternating 100 ETH / 80 wstETH", steps: []chainStep{
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952249101408000000", chainRevert: false},
		{inWei: "80000000000000000000", dir1to0: false, chainOut: "99959692751572000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952250871780000000", chainRevert: false},
		{inWei: "80000000000000000000", dir1to0: false, chainOut: "99959690538434000000", chainRevert: false},
		{inWei: "100000000000000000000", dir1to0: true, chainOut: "79952252641720000000", chainRevert: false},
		{inWei: "80000000000000000000", dir1to0: false, chainOut: "99959688325835000000", chainRevert: false},
	}},
}

func TestChainState_WeiExactVsChain(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	for _, sc := range chainScenarios {
		t.Run(sc.name, func(t *testing.T) {
			sim, err := NewPoolSimulator(ep)
			require.NoError(t, err)
			for i, st := range sc.steps {
				tIn, tOut := sim.Info.Tokens[1], sim.Info.Tokens[0]
				if !st.dir1to0 {
					tIn, tOut = sim.Info.Tokens[0], sim.Info.Tokens[1]
				}
				amt, ok := new(big.Int).SetString(st.inWei, 10)
				require.True(t, ok)
				res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: poolpkg.TokenAmount{Token: tIn, Amount: amt}, TokenOut: tOut})
				if st.chainRevert {
					require.Error(t, err, "step %d must revert like the chain", i+1)
					continue
				}
				require.NoError(t, err, "step %d", i+1)
				require.Equal(t, st.chainOut, res.TokenAmountOut.Amount.String(), "step %d wei-exact", i+1)
				testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
					TokenAmountIn:  poolpkg.TokenAmount{Token: tIn, Amount: amt},
					TokenAmountOut: *res.TokenAmountOut,
					SwapInfo:       res.SwapInfo,
				})
			}
			if sc.maxOkWei != "" {
				tIn, tOut := sim.Info.Tokens[1], sim.Info.Tokens[0]
				if !sc.maxOkDir1to0 {
					tIn, tOut = sim.Info.Tokens[0], sim.Info.Tokens[1]
				}
				amt, _ := new(big.Int).SetString(sc.maxOkWei, 10)
				res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: poolpkg.TokenAmount{Token: tIn, Amount: amt}, TokenOut: tOut})
				require.NoError(t, err, "boundary maxOk")
				require.Equal(t, sc.maxOkOut, res.TokenAmountOut.Amount.String(), "boundary maxOk wei-exact")
			}
		})
	}
}

func fixtureSim(t *testing.T) *PoolSimulator {
	t.Helper()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

// A new-module pool whose token0 config decimals field was never rewritten (==10) must still quote
// 11026. The module variant comes from the persisted implementation-probe flag, not the config word:
// recomputing OldModule from the bad decimals bits (the old behavior) misreads the pool as old module
// and skips the 11026 gate, so this fails without the fix.
func TestNewModuleUnrewrittenDecimals_Reverts11026(t *testing.T) {
	t.Parallel()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	var ex PoolExtra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &ex))
	// token0 decimals bits 44-48 = 10 (unrewritten); the probe flag stays new-module (false).
	ex.ChainState.ConfigWord0 = testSetBits(ex.ChainState.ConfigWord0,
		new(big.Int).Not(new(big.Int).Lsh(big.NewInt(31), 44)), big.NewInt(10), 44)
	ex.ChainState.OldModule = false
	b, err := json.Marshal(ex)
	require.NoError(t, err)
	ep.Extra = string(b)

	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	require.False(t, sim.ChainState.OldModule, "simulator must trust the persisted probe flag")
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: sim.Info.Tokens[1], Amount: bignumber.NewBig("1000000000000000000")},
		TokenOut:      sim.Info.Tokens[0]})
	require.ErrorIs(t, err, ErrTokenDecimalsOutOfRange)
}

// newArbWstEthWethSim builds a simulator from the real arbitrum pool
// 0x0b1a513ee24972daef112bc777a5610d4325c9e7 (wstETH/WETH) state captured at block 531633749.
// token0 = wstETH, token1 = WETH.
func newArbWstEthWethSim(t *testing.T) *PoolSimulator {
	t.Helper()
	flat := func(v string) TokenLimit {
		return TokenLimit{Available: big256.New(v), ExpandsTo: big256.New(v), ExpandDuration: uint256.NewInt(0)}
	}
	return &PoolSimulator{
		Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
			Address:     "0x0b1a513ee24972daef112bc777a5610d4325c9e7",
			Exchange:    DexType,
			Type:        DexType,
			Tokens:      []string{"0x5979d7b546e38e414f7e9822514be443a4800529", "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"},
			Reserves:    []uint256.Int{*big256.New("524903660343485000000"), *big256.New("217561206816736000000")},
			BlockNumber: 531633749,
		}},
		SwapFee: *uint256.NewInt(500),
		CollateralReserves: CollateralReserves{
			Token0RealReserves:      big256.New("273107574969880"),
			Token1RealReserves:      big256.New("113200401344918"),
			Token0ImaginaryReserves: big256.New("363271411124563591"),
			Token1ImaginaryReserves: big256.New("453914354183220170"),
		},
		DebtReserves: DebtReserves{
			Token0Debt:              big256.New("83541650732259"),
			Token1Debt:              big256.New("314860579486124"),
			Token0RealReserves:      big256.New("251796085373605"),
			Token1RealReserves:      big256.New("104360805471818"),
			Token0ImaginaryReserves: big256.New("334919191556659999"),
			Token1ImaginaryReserves: big256.New("418487721589682220"),
		},
		DexLimits: DexLimits{
			WithdrawableToken0: flat("273107574969880177349"),
			WithdrawableToken1: flat("113200401344918060011"),
			BorrowableToken0:   flat("419409565847217172145"),
			BorrowableToken1:   flat("319222747670085964708"),
		},
		CenterPrice:    big256.New("1251398161379955310000000000"),
		Token0Decimals: 18,
		Token1Decimals: 18,
		SyncTimestamp:  time.Now().Unix(),
		StaticExtra:    StaticExtra{HasNative: true},
	}
}

// quoteAndApply runs CalcAmountOut then UpdateBalance, mirroring one use of the pool in a route.
func quoteAndApply(s *PoolSimulator, tokenIn string, amountIn *big.Int) (*big.Int, error) {
	res, err := testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenOut:      lo.Ternary(tokenIn == s.Info.Tokens[0], s.Info.Tokens[1], s.Info.Tokens[0]),
	})
	if err != nil {
		return nil, err
	}
	testutil.LegacySim{IPoolSim: s}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  poolpkg.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	return res.TokenAmountOut.Amount, nil
}

// requireClose asserts out matches the chain amount within a few 1e12-adjusted units (the grid
// granularity of fromAdjustedAmount for 18-decimal tokens is 1e6 wei).
func requireClose(t *testing.T, want, got *big.Int) {
	t.Helper()
	diff := new(big.Int).Abs(new(big.Int).Sub(want, got))
	require.LessOrEqual(t, diff.Cmp(big.NewInt(1e7)), 0, "want %s got %s diff %s", want, got, diff)
}

// TestPaybackExceedsDebt_Single pins single swaps that revert on chain with Panic(0x11) because the
// debt-pool payback of the input token exceeds the pool's borrow balance of that token.
// Chain results captured at block 531633748.
func TestPaybackExceedsDebt_Single(t *testing.T) {
	t.Parallel()
	wstETH, weth := "0x5979d7b546e38e414f7e9822514be443a4800529", "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"
	cases := []struct {
		name      string
		tokenIn   string
		amountIn  string
		expectOut string // empty => chain reverted, dex-lib must error
	}{
		{"600 WETH ok", weth, "600000000000000000000", "479615180687635000000"},
		{"656.59 WETH payback underflow", weth, "656590000000000000000", ""},
		{"1000 WETH payback underflow", weth, "1000000000000000000000", ""},
		{"170 wstETH ok", wstETH, "170000000000000000000", "212260279543228000000"},
		{"180 wstETH payback underflow", wstETH, "180000000000000000000", ""},
		{"250 wstETH payback underflow", wstETH, "250000000000000000000", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newArbWstEthWethSim(t)
			out, err := quoteAndApply(s, tc.tokenIn, bignumber.NewBig(tc.amountIn))
			if tc.expectOut == "" {
				require.ErrorIs(t, err, ErrPaybackExceedsDebt, "chain reverted with Panic(0x11); dex-lib must error")
				return
			}
			require.NoError(t, err)
			requireClose(t, bignumber.NewBig(tc.expectOut), out)
		})
	}
}

// TestPaybackExceedsDebt_Sequence pins 6-swap WETH routes on chain: 6x110 reverts at the 6th use with
// Panic(0x11) (after five paybacks the WETH debt is nearly exhausted), while 6x109 fully succeeds, so
// the guard must not over-reject. Intermediate outputs drift by a few adjusted units from the
// pre-existing debt-reserve update approximation, so only the first output is anchored.
func TestPaybackExceedsDebt_Sequence(t *testing.T) {
	t.Parallel()
	weth := "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"
	for _, tc := range []struct {
		amountIn, firstOut string
		failsAt            int // 1-based step that reverts on chain, 0 = all succeed
	}{
		{"110000000000000000000", "87978806004077000000", 6},
		{"109000000000000000000", "", 0},
	} {
		s := newArbWstEthWethSim(t)
		for i := 1; i <= 6; i++ {
			out, err := quoteAndApply(s, weth, bignumber.NewBig(tc.amountIn))
			if i == tc.failsAt {
				require.ErrorIs(t, err, ErrPaybackExceedsDebt, "step %d: chain reverted with Panic(0x11); dex-lib must error", i)
				break
			}
			require.NoError(t, err, "amountIn %s step %d succeeds on chain", tc.amountIn, i)
			if i == 1 && tc.firstOut != "" {
				requireClose(t, bignumber.NewBig(tc.firstOut), out)
			}
		}
	}
}

// Crash regression: on debt-OFF pools the disabled debt side must never reach the
// ratio/utilization math. The reviewer saw a division-by-zero panic in ratiosUtil on the second
// same-direction swap (eth 0xb96cee75, plasma 0x36a905dc). These snapshots are tracked at the fork
// blocks used by the on-chain harness; outputs are pinned to the wei-exact values the harness
// verified against the chain with the block timestamp pinned to the tracked snapshot.

const ethDebtOffFixture = `{"address":"0xb96cee75211700bc148b95b1c907d726791f4457","swapFee":0.02,"exchange":"fluid-dex-t1","timestamp":1796817586,"reserves":["7268937188763187682000000","8585450620206"],"tokens":[{"address":"0x5086bf358635b81d8c47c66d1c8b9e567db70c72","decimals":18,"swappable":true},{"address":"0xdac17f958d2ee523a2206206994597c13d831ec7","decimals":6,"swappable":true}],"extra":"{\"CollateralReserves\":{\"token0RealReserves\":7268937188763187682,\"token1RealReserves\":17170901240412000000,\"token0ImaginaryReserves\":8218884524411963155373,\"token1ImaginaryReserves\":9192049757899541207907},\"DebtReserves\":{\"token0Debt\":0,\"token1Debt\":0,\"token0RealReserves\":0,\"token1RealReserves\":0,\"token0ImaginaryReserves\":0,\"token1ImaginaryReserves\":0},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":7268937188763187682476032,\"expandsTo\":7268937188763187682476032,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":8585450620206,\"expandsTo\":8585450620206,\"expandDuration\":0},\"borrowableToken0\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0},\"borrowableToken1\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0}},\"CenterPrice\":1118706325177138400000000000,\"chainState\":{\"rawSupply0\":7268937188763187682476032,\"rawSupply1\":14773942026274,\"rawBorrow0\":0,\"rawBorrow1\":0,\"supply0Interest\":true,\"supply1Interest\":true,\"borrow0Interest\":false,\"borrow1Interest\":false,\"supplyExPrice0\":1000000000000,\"supplyExPrice1\":1162242359546,\"borrowExPrice0\":1000000000000,\"borrowExPrice1\":1230231480785,\"geometricMean\":1117304963828885427351701596,\"upperRange\":1120386905535441562343515272,\"lowerRange\":1114231499876429846400000000,\"fee\":200,\"revenueCut\":99995000,\"colEnabled\":true,\"debtEnabled\":false,\"timestamp\":1796798199,\"userSupplyWord0\":399563538111794400973640093137103227152533818084599876013031467063,\"userSupplyWord1\":22661282176421434290923570854605075732203934426126186882261988384162774533121,\"userBorrowWord0\":0,\"userBorrowWord1\":0,\"configWord0\":45671926166590716196341031100955122796855681748063939461120,\"configWord1\":56186462827965875599994536031686484651184201045500334965279,\"totalAmountsWord0\":15871829757707675421,\"totalAmountsWord1\":6882589021080862043686073054524450876429419618046006272,\"configs2Word0\":0,\"configs2Word1\":0,\"maxUtilDex0\":10000,\"maxUtilDex1\":10000,\"liquidityBalance0\":33299228859513395479759007,\"liquidityBalance1\":29224869608158}}","staticExtra":"{\"dexReservesResolver\":\"0x05Bd8269A20C472b148246De20E6852091BF16Ff\",\"hasNative\":false}","blockNumber":26590888}`

const plasmaDebtOffFixture = `{"address":"0x36a905dcd12c0201f884fafda71e63e9547975da","swapFee":0.02,"exchange":"fluid-dex-t1","timestamp":1796817937,"reserves":["123246451191780552000000","380012359631"],"tokens":[{"address":"0x0b2b2b2076d95dda7817e785989fe353fe955ef9","decimals":18,"swappable":true},{"address":"0xb8ce59fc3717ada4c02eadf9682a9e934f625ebb","decimals":6,"swappable":true}],"extra":"{\"CollateralReserves\":{\"token0RealReserves\":123246451191780552,\"token1RealReserves\":380012359631000000,\"token0ImaginaryReserves\":166833547661881841666,\"token1ImaginaryReserves\":188729250813219535713},\"DebtReserves\":{\"token0Debt\":0,\"token1Debt\":0,\"token0RealReserves\":0,\"token1RealReserves\":0,\"token0ImaginaryReserves\":0,\"token1ImaginaryReserves\":0},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":123246451191780552474624,\"expandsTo\":123246451191780552474624,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":380012359631,\"expandsTo\":380012359631,\"expandDuration\":0},\"borrowableToken0\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0},\"borrowableToken1\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0}},\"CenterPrice\":1131216673559763591000000000,\"chainState\":{\"rawSupply0\":123246451191780552474624,\"rawSupply1\":360330849720,\"rawBorrow0\":0,\"rawBorrow1\":0,\"supply0Interest\":true,\"supply1Interest\":true,\"borrow0Interest\":false,\"borrow1Interest\":false,\"supplyExPrice0\":1000000000000,\"supplyExPrice1\":1054620663002,\"borrowExPrice0\":1000000000000,\"borrowExPrice1\":1073479129731,\"geometricMean\":1129799640968502482097097393,\"upperRange\":1132916047631210406609914872,\"lowerRange\":1126691806865524536636000000,\"fee\":200,\"revenueCut\":99995000,\"colEnabled\":true,\"debtEnabled\":false,\"timestamp\":1796816414,\"userSupplyWord0\":290963451204683320171966240206133106343080046321887199023330747947,\"userSupplyWord1\":323809264829337081404043945373586469938633875484718203443292631041,\"userBorrowWord0\":0,\"userBorrowWord1\":0,\"configWord0\":45671926166590716196341031100955122805947044272641231290368,\"configWord1\":49026827281365841538125069787974815395159120175943601619434,\"totalAmountsWord0\":12035944805714922012,\"totalAmountsWord1\":642618664653065069745536355780670492227481702735194368,\"configs2Word0\":0,\"configs2Word1\":0,\"maxUtilDex0\":10000,\"maxUtilDex1\":10000,\"liquidityBalance0\":12620608475195074384764073,\"liquidityBalance1\":4617469561373}}","staticExtra":"{\"dexReservesResolver\":\"0x05Bd8269A20C472b148246De20E6852091BF16Ff\",\"hasNative\":false}","blockNumber":39840726}`

func TestDebtOffReuse_NoPanicPinnedOutputs(t *testing.T) {
	t.Parallel()
	amts := []*big.Int{big.NewInt(1e18), big.NewInt(1e18), big.NewInt(1e6)}
	for _, tc := range []struct {
		fixture string
		want    [3]string
	}{
		{ethDebtOffFixture, [3]string{"1118182", "1118182", "893950856124000000"}},
		{plasmaDebtOffFixture, [3]string{"1131016", "1131016", "883806740867000000"}},
	} {
		var ep entity.Pool
		require.NoError(t, json.Unmarshal([]byte(tc.fixture), &ep))
		sim, err := NewPoolSimulator(ep)
		require.NoError(t, err)
		require.False(t, sim.ChainState.DebtEnabled)
		// same direction twice, then reverse — the sequence that crashed pre-round-7 code
		for i, dir := range []bool{true, true, false} {
			in, out := ep.Tokens[0].Address, ep.Tokens[1].Address
			if !dir {
				in, out = out, in
			}
			res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{Token: in, Amount: amts[i]},
				TokenOut:      out,
			})
			require.NoError(t, err, "step %d", i)
			require.Equal(t, tc.want[i], res.TokenAmountOut.Amount.String(), "step %d", i)
			testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
				TokenAmountIn:  poolpkg.TokenAmount{Token: in, Amount: amts[i]},
				TokenAmountOut: poolpkg.TokenAmount{Token: out, Amount: res.TokenAmountOut.Amount},
				SwapInfo:       res.SwapInfo,
			})
		}
		// a further quote on the evolved state must return a result or an error, never panic
		require.NotPanics(t, func() {
			_, _ = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{Token: ep.Tokens[0].Address, Amount: big.NewInt(1e15)},
				TokenOut:      ep.Tokens[1].Address,
			})
		})
	}
}

// fullStateJSON snapshots every mutable part of the simulator so clone isolation can be asserted on
// the whole state, not just the reserves.
func fullStateJSON(t *testing.T, s *PoolSimulator) string {
	t.Helper()
	b, err := json.Marshal(struct {
		CS   *ChainState
		Col  CollateralReserves
		Debt DebtReserves
		Lim  DexLimits
		Res  []uint256.Int
	}{s.ChainState, s.CollateralReserves, s.DebtReserves, s.DexLimits, s.Info.Reserves})
	require.NoError(t, err)
	return string(b)
}

type reuseSwap struct {
	tok string
	amt *big.Int
}

func applyReuseSeq(t *testing.T, s *PoolSimulator, swaps []reuseSwap) {
	t.Helper()
	for _, sw := range swaps {
		out := s.Info.Tokens[1]
		if sw.tok == s.Info.Tokens[1] {
			out = s.Info.Tokens[0]
		}
		in := poolpkg.TokenAmount{Token: sw.tok, Amount: sw.amt}
		r, err := testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: in, TokenOut: out})
		require.NoError(t, err)
		testutil.LegacySim{IPoolSim: s}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *r.TokenAmountOut, SwapInfo: r.SwapInfo})
	}
}

// TestCloneIsolation_ReuseSequences runs a multi-swap reuse sequence on clones in both orders and
// asserts the original simulator's full state is untouched — CloneState must deep-copy everything
// UpdateBalance writes (ChainState words, reserves, limits, Info.Reserves) and rebuild the view.
func TestCloneIsolation_ReuseSequences(t *testing.T) {
	t.Parallel()
	orig := fixtureSim(t)
	orig.ChainState.ColEnabled, orig.ChainState.DebtEnabled = true, true
	before := fullStateJSON(t, orig)

	t0, t1 := orig.Info.Tokens[0], orig.Info.Tokens[1]
	seq := []reuseSwap{
		{t0, big.NewInt(1e18)},
		{t1, big.NewInt(5e17)},
		{t0, big.NewInt(2e18)},
	}
	rev := []reuseSwap{seq[2], seq[1], seq[0]}

	forward := orig.CloneState().(*PoolSimulator)
	applyReuseSeq(t, forward, seq)
	reverse := orig.CloneState().(*PoolSimulator)
	applyReuseSeq(t, reverse, rev)

	require.Equal(t, before, fullStateJSON(t, orig), "original state mutated by clone reuse")
	require.NotEqual(t, before, fullStateJSON(t, forward), "forward clone did not evolve")
	require.NotEqual(t, before, fullStateJSON(t, reverse), "reverse clone did not evolve")
}

// TestPoolSimulator_CalcAmountInRoundTrip exercises the exact-out inverse against CalcAmountOut via
// the shared helper on a real chain-state fixture (both smart pools enabled).
func TestPoolSimulator_CalcAmountInRoundTrip(t *testing.T) {
	t.Parallel()
	p := fixtureSim(t)
	p.ChainState.ColEnabled, p.ChainState.DebtEnabled = true, true
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: p}, 16)
}

// CalcAmountIn leaves no NewChainState; UpdateBalance must drop the stale ChainState so the rest of
// the route uses the legacy path. CalcAmountIn -> UpdateBalance -> CalcAmountOut must equal the same
// sequence on a simulator that never had a ChainState.
func TestCalcAmountIn_UpdateBalance_LegacyContinuation(t *testing.T) {
	t.Parallel()
	outAmt := bignumber.NewBig("1000000000000000000")

	withCS := fixtureSim(t)
	resIn, err := testutil.LegacySim{IPoolSim: withCS}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: poolpkg.TokenAmount{Token: withCS.Info.Tokens[1], Amount: outAmt},
		TokenIn:        withCS.Info.Tokens[0]})
	require.NoError(t, err)
	testutil.LegacySim{IPoolSim: withCS}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  *resIn.TokenAmountIn,
		TokenAmountOut: poolpkg.TokenAmount{Token: withCS.Info.Tokens[1], Amount: outAmt},
		SwapInfo:       resIn.SwapInfo,
	})
	require.Nil(t, withCS.ChainState, "stale ChainState must be cleared after a legacy (exact-out) update")
	gotNew, err := testutil.LegacySim{IPoolSim: withCS}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: withCS.Info.Tokens[0], Amount: bignumber.NewBig("1000000000000000000")},
		TokenOut:      withCS.Info.Tokens[1]})
	require.NoError(t, err)

	legacy := fixtureSim(t)
	legacy.ChainState = nil
	resInL, err := testutil.LegacySim{IPoolSim: legacy}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: poolpkg.TokenAmount{Token: legacy.Info.Tokens[1], Amount: outAmt},
		TokenIn:        legacy.Info.Tokens[0]})
	require.NoError(t, err)
	testutil.LegacySim{IPoolSim: legacy}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  *resInL.TokenAmountIn,
		TokenAmountOut: poolpkg.TokenAmount{Token: legacy.Info.Tokens[1], Amount: outAmt},
		SwapInfo:       resInL.SwapInfo,
	})
	gotLegacy, err := testutil.LegacySim{IPoolSim: legacy}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: legacy.Info.Tokens[0], Amount: bignumber.NewBig("1000000000000000000")},
		TokenOut:      legacy.Info.Tokens[1]})
	require.NoError(t, err)
	require.Equal(t, gotLegacy.TokenAmountOut.Amount.String(), gotNew.TokenAmountOut.Amount.String())
}

// Once UpdateBalance cannot derive reserves from the evolved ChainState the simulator fails closed —
// every later CalcAmountOut AND CalcAmountIn errors instead of quoting stale reserves.
func TestDeriveReserves_FailClosed(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)
	tIn, tOut := sim.Info.Tokens[1], sim.Info.Tokens[0]
	one := big.NewInt(1e18)

	res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tIn, Amount: one}, TokenOut: tOut})
	require.NoError(t, err)

	// Craft a degenerate evolved state: enabled debt with all debt paid back -> resolver view divides
	// by zero. deriveReservesSafe returns an error; UpdateBalance must latch it.
	bad := res.SwapInfo.(SwapInfo)
	bad.NewChainState = sim.ChainState.clone()
	bad.NewChainState.DebtEnabled = true
	bad.NewChainState.RawBorrow0 = new(uint256.Int)
	bad.NewChainState.RawBorrow1 = new(uint256.Int)
	res.SwapInfo = bad
	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  poolpkg.TokenAmount{Token: tIn, Amount: one},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	require.Error(t, sim.deriveErr)

	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tIn, Amount: one}, TokenOut: tOut})
	require.ErrorIs(t, err, sim.deriveErr, "later exact-in quotes must fail closed")
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: poolpkg.TokenAmount{Token: tOut, Amount: one}, TokenIn: tIn})
	require.ErrorIs(t, err, sim.deriveErr, "later exact-out quotes must fail closed")
}

// goldenDigest pins the current quote amounts for snapshots without ChainState (legacy path).
// A quote must keep returning the same amounts and the same SwapInfo, and must never touch the pool state.
const goldenDigest = "2a85c5644fef93b0b848398ee05a893477c38048514d58d46e47bd93a40cf08b"

func equivalencePools() []*PoolSimulator {
	var pools []*PoolSimulator
	for mode := range 3 { // 0 both pools, 1 collateral only, 2 debt only
		p := newSplitRoutingPool()
		p.SyncTimestamp = time.Now().Unix()
		switch mode {
		case 1:
			p.DebtReserves = DebtReserves{Token0Debt: new(uint256.Int), Token1Debt: new(uint256.Int), Token0RealReserves: new(uint256.Int),
				Token1RealReserves: new(uint256.Int), Token0ImaginaryReserves: new(uint256.Int), Token1ImaginaryReserves: new(uint256.Int)}
		case 2:
			p.CollateralReserves = CollateralReserves{Token0RealReserves: new(uint256.Int), Token1RealReserves: new(uint256.Int),
				Token0ImaginaryReserves: new(uint256.Int), Token1ImaginaryReserves: new(uint256.Int)}
		}
		pools = append(pools, p)
	}
	return pools
}

func TestCalcAmountOutEquivalence(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	h := sha256.New()
	for _, p := range equivalencePools() {
		before := fmt.Sprint(p.CollateralReserves, p.DebtReserves, p.DexLimits, testutil.LegacySim{IPoolSim: p}.GetReserves())
		for i := range 400 {
			in, out := p.Info.Tokens[i%2], p.Info.Tokens[1-i%2]
			amt := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(40+rng.Intn(18))))
			tin := poolpkg.TokenAmount{Token: in, Amount: amt}
			res, err := testutil.LegacySim{IPoolSim: p}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
			if err != nil {
				_, _ = fmt.Fprintln(h, "err", err)
				continue
			}
			// the digest predates the removal of CalcAmountOutResult.Fee: no ChainState here, so fee = in*SwapFee/1e6
			fee := new(big.Int).Div(new(big.Int).Mul(amt, p.SwapFee.ToBig()), big.NewInt(1e6))
			_, _ = fmt.Fprintln(h, res.TokenAmountOut.Amount, fee, res.Gas, res.SwapInfo)
			if i%3 == 0 {
				testutil.LegacySim{IPoolSim: p}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: tin, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
			}
			// a quote must not touch the state: a clone taken now must still match after a later quote
			c := p.CloneState().(*PoolSimulator)
			snap := fmt.Sprint(c.CollateralReserves, c.DebtReserves, c.DexLimits)
			_, _ = testutil.LegacySim{IPoolSim: p}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
			require.Equal(t, snap, fmt.Sprint(p.CollateralReserves, p.DebtReserves, p.DexLimits))
		}
		_, _ = fmt.Fprintln(h, before, p.CollateralReserves, p.DebtReserves, p.DexLimits, testutil.LegacySim{IPoolSim: p}.GetReserves())
	}
	got := fmt.Sprintf("%x", h.Sum(nil))
	require.Equal(t, goldenDigest, got)
}

// The CalcAmountOut result is built from one backing struct filled with big256.ToBigBacked, so the
// result costs one allocation instead of ~7 scattered ones. Without the backing struct the total
// allocs/op of a quote exceeds the cap and this fails. Not parallel: AllocsPerRun panics while
// parallel tests are running.
func TestCalcAmountOutResultOneBackingAllocation(t *testing.T) {
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	param := testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: sim.Info.Tokens[1], Amount: big.NewInt(1_000_000_000_000_000_000)},
		TokenOut:      sim.Info.Tokens[0],
	}
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(param)
	require.NoError(t, err)
	allocs := testing.AllocsPerRun(200, func() { _, _ = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(param) })
	require.LessOrEqual(t, allocs, float64(52))
}
