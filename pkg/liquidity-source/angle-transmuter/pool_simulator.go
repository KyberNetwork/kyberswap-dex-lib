package angletransmuter

import (
	"math/big"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// nowFunc is the wall clock the simulator evaluates Chainlink staleness against. Tests override it.
var nowFunc = func() uint64 { return uint64(time.Now().Unix()) }

type (
	PoolSimulator struct {
		pool.Pool
		Decimals   []uint8
		Transmuter TransmuterState

		// quoteAt is the indexing clock (snapshot time); 0 means nowFunc.
		quoteAt int64
	}
)

var _ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
	sim, err := NewPoolSimulator(params.EntityPool)
	if err != nil {
		return nil, err
	}
	if t := pool.QuoteTime(params.Opts.StaleCheck, params.EntityPool.Timestamp); !t.IsZero() {
		sim.quoteAt = t.Unix()
	}
	return sim, nil
})

// now is the quote clock: the indexing snapshot time when set, else nowFunc.
func (s *PoolSimulator) now() uint64 {
	if s.quoteAt > 0 {
		return uint64(s.quoteAt)
	}
	return nowFunc()
}

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	tokens := lo.Map(p.Tokens, func(e *entity.PoolToken, _ int) string { return e.Address })
	reserves := lo.Map(p.Reserves, func(e string, _ int) *big.Int { return bignum.NewBig(e) })

	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     p.Address,
			Exchange:    p.Exchange,
			Type:        p.Type,
			Tokens:      tokens,
			Reserves:    reserves,
			BlockNumber: p.BlockNumber,
		},
		Decimals:   lo.Map(p.Tokens, func(e *entity.PoolToken, _ int) uint8 { return e.Decimals }),
		Transmuter: extra.Transmuter,
	}, nil
}

// https://github.com/AngleProtocol/angle-transmuter/blob/6e1f2eb1f961d6c3b1cdaefe068d967c33c41936/contracts/transmuter/facets/Swapper.sol#L177
func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn == indexOut {
		return nil, ErrInvalidToken
	}

	amountIn, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrInvalidAmountIn
	}

	if amountIn.Sign() <= 0 {
		return nil, ErrInvalidSwap
	}

	isMint := indexOut == len(s.Info.Tokens)-1
	collateral := lo.Ternary(isMint, tokenIn, tokenOut)

	// A token outside Collaterals would otherwise yield a zero state with a nil StablecoinsIssued.
	collatInfo, ok := s.Transmuter.Collaterals[collateral]
	if !ok {
		return nil, ErrInvalidToken
	}

	var amountOut *uint256.Int
	if isMint {
		if !collatInfo.IsMintLive {
			return nil, ErrMintPaused
		}

		oracleValue, err := s._readMint(collateral)
		if err != nil {
			return nil, err
		}

		amountOut, err = _quoteMintExactInput(oracleValue, amountIn, &collatInfo, &s.Transmuter,
			collatInfo.StablecoinCap, s.Decimals[indexIn])
		if err != nil {
			return nil, err
		}

		if err = s.checkHardCaps(&collatInfo, amountOut); err != nil {
			return nil, err
		}
	} else {
		if !collatInfo.IsBurnLive {
			return nil, ErrBurnPaused
		}
		// Swapper._swap burn: `if (collatInfo.onlyWhitelisted > 0 && !checkWhitelist(..., to))
		// revert NotWhitelisted()`. The router's executor is not a whitelisted recipient.
		if collatInfo.OnlyWhitelisted {
			return nil, ErrNotWhitelisted
		}

		oracleValue, minRatio, err := s._getBurnOracle(collateral)
		if err != nil {
			return nil, err
		}

		amountOut, err = _quoteBurnExactInput(oracleValue, minRatio, amountIn, &collatInfo, &s.Transmuter,
			s.Decimals[indexOut])
		if err != nil {
			return nil, err
		}

		if err = s.checkAmounts(&collatInfo, amountIn, amountOut); err != nil {
			return nil, err
		}
	}

	if amountOut.Sign() <= 0 {
		return nil, ErrInvalidSwap
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: big.NewInt(0),
		},
		Gas: lo.Ternary(isMint, defaultMintGas, defaultBurnGas),
	}, nil
}

func (s *PoolSimulator) checkAmounts(collatInfo *CollateralState, amountIn, amountOut *uint256.Int) error {
	if collatInfo.IsManaged {
		return ErrUnsupportedBurnCollateral
	}

	if s.Transmuter.Normalizer == nil {
		// Legacy snapshot: pre-tracking checks on the stored denormalized issuance.
		issued := collatInfo.StablecoinsFromCollateral
		if issued == nil || issued.Lt(amountIn) {
			return ErrInsufficientStablecoinIssued
		}
		if !amountIn.Lt(s.Transmuter.TotalStablecoinIssued) {
			return ErrCannotBurnAllStableIssued
		}
	} else {
		// Swapper.sol _swap burn: changeAmount = amountIn * BASE_27 / normalizer (checked mul,
		// floor). Parallel reverts CannotBurnAllStableIssued when changeAmount >=
		// ts.normalizedStables; Angle has no such guard and only underflows when changeAmount
		// exceeds ts.normalizedStables, so burning exactly all issued is allowed there. Then the
		// per-collateral subtraction underflows when changeAmount exceeds its issuance.
		changeAmount, overflow := new(uint256.Int).MulOverflow(amountIn, BASE_27)
		if overflow {
			return ErrMulOverflow
		}
		changeAmount.Div(changeAmount, s.Transmuter.Normalizer)
		if changeAmount.Gt(s.Transmuter.NormalizedStables) ||
			(!s.Transmuter.IsAngle && changeAmount.Eq(s.Transmuter.NormalizedStables)) {
			return ErrCannotBurnAllStableIssued
		}
		if collatInfo.NormalizedStables == nil || changeAmount.Gt(collatInfo.NormalizedStables) {
			return ErrInsufficientStablecoinIssued
		}
	}
	if amountOut.Gt(collatInfo.Balance) {
		return ErrInsufficientBalance
	}
	return nil
}

func (s *PoolSimulator) checkHardCaps(collatInfo *CollateralState, amountOut *uint256.Int) error {
	if !shouldCheckHardCaps(s.GetExchange()) {
		return nil
	}
	return _checkMintCap(collatInfo, amountOut, &s.Transmuter, collatInfo.StablecoinCap)
}

func (s *PoolSimulator) _getBurnOracle(collateral string) (*uint256.Int, *uint256.Int, error) {
	var oracleValue *uint256.Int
	minRatio := newBASE18()
	for collat := range s.Transmuter.Collaterals {
		value, ratio, err := s._readBurn(collat)
		if err != nil {
			return nil, nil, err
		}
		if strings.EqualFold(collat, collateral) {
			oracleValue = value
		}
		if ratio.Lt(minRatio) {
			minRatio = ratio
		}
	}
	return oracleValue, minRatio, nil
}

func (s *PoolSimulator) _readMint(collateral string) (*uint256.Int, error) {
	configOracle := s.Transmuter.Collaterals[collateral].Config
	if configOracle.OracleType == EXTERNAL {
		return newBASE18(), nil
	}
	spot, target, err := s._readSpotAndTarget(collateral)
	if err != nil {
		return nil, err
	}

	if target.Lt(spot) {
		spot = target
	}

	return spot, nil
}

func (s *PoolSimulator) _readBurn(collateral string) (*uint256.Int, *uint256.Int, error) {
	configOracle := s.Transmuter.Collaterals[collateral].Config
	if configOracle.OracleType == EXTERNAL {
		return newBASE18(), newBASE18(), nil
	}

	spot, target, err := s._readSpotAndTarget(collateral)
	if err != nil {
		return nil, nil, err
	}

	ratio, uB := newBASE18(), newBASE18()
	uB.MulDivOverflow(target, uB.Sub(uB, configOracle.Hyperparameters.BurnRatioDeviation), BASE_18)
	if spot.Lt(uB) {
		ratio.MulDivOverflow(ratio, spot, target)
	} else if spot.Lt(target) {
		spot = target
	}
	return spot, ratio, nil
}

func (s *PoolSimulator) _readSpotAndTarget(collateral string) (*uint256.Int, *uint256.Int, error) {
	configOracle := s.Transmuter.Collaterals[collateral].Config
	targetPrice, err := s._read(configOracle.TargetType, configOracle.TargetFeed, newBASE18())
	if err != nil {
		return nil, nil, err
	}

	oracleValue, err := s._read(configOracle.OracleType, configOracle.OracleFeed, new(uint256.Int).Set(targetPrice))
	if err != nil {
		return nil, nil, err
	}
	lB, uB := new(uint256.Int), new(uint256.Int)
	lB.MulDivOverflow(targetPrice, lB.Sub(BASE_18, configOracle.Hyperparameters.UserDeviation), BASE_18)
	uB.MulDivOverflow(targetPrice, uB.Add(BASE_18, configOracle.Hyperparameters.UserDeviation), BASE_18)
	if lB.Lt(oracleValue) && !uB.Lt(oracleValue) {
		oracleValue = targetPrice
	}
	return oracleValue, targetPrice, nil
}

func (s *PoolSimulator) _read(oracleType OracleReadType, oracleFeed OracleFeed, baseValue *uint256.Int) (*uint256.Int, error) {
	switch oracleType {
	case CHAINLINK_FEEDS:
		if !oracleFeed.IsChainLink {
			return nil, ErrInvalidOracle
		}
		price := s._quoteAmount(OracleQuoteType(oracleFeed.Chainlink.QuoteType), baseValue)
		for i := range oracleFeed.Chainlink.CircuitChainlink {
			// LibOracle.readChainlinkFeed: `if (ratio <= 0 || block.timestamp - updatedAt >
			// stalePeriod) revert InvalidChainlinkRate()`. The uint64 subtraction wraps when
			// updatedAt is in the future, rejecting like the chain's checked-sub panic.
			answer := oracleFeed.Chainlink.Answers[i]
			if answer.Sign() <= 0 ||
				s.now()-oracleFeed.Chainlink.UpdatedAt[i] > uint64(oracleFeed.Chainlink.StalePeriods[i]) {
				return nil, ErrInvalidChainlinkRate
			}
			if oracleFeed.Chainlink.CircuitChainIsMultiplied[i] == 1 {
				// (_quoteAmount * uint256(ratio)) / (10 ** decimals);
				price.MulDivOverflow(price, answer, u256.TenPow(oracleFeed.Chainlink.ChainlinkDecimals[i]))
			} else {
				// (_quoteAmount * (10 ** decimals)) / uint256(ratio);
				price.MulDivOverflow(price, u256.TenPow(oracleFeed.Chainlink.ChainlinkDecimals[i]), answer)
			}
		}
		return price, nil
	case STABLE:
		return newBASE18(), nil
	case NO_ORACLE:
		return baseValue, nil
	case WSTETH:
		return nil, ErrUnimplemented
	case CBETH:
		return nil, ErrUnimplemented
	case RETH:
		return nil, ErrUnimplemented
	case SFRXETH:
		return nil, ErrUnimplemented
	case PYTH:
		if !oracleFeed.IsPyth {
			return nil, ErrInvalidOracle
		}
		price := s._quoteAmount(OracleQuoteType(oracleFeed.Pyth.QuoteType), baseValue)
		for i := range oracleFeed.Pyth.FeedIds {
			// LibOracle.readPythFeed: getPriceNoOlderThan(feedId, stalePeriod) reverts StalePrice
			// when publishTime < block.timestamp - stalePeriod (a future publishTime passes),
			// then `if (pythData.price <= 0) revert InvalidRate()`.
			var publishTime uint64
			if ts := oracleFeed.Pyth.PythState[i].Timestamp; ts != nil {
				publishTime = ts.Uint64()
			}
			stalePeriod := uint64(oracleFeed.Pyth.StalePeriods[i])
			if s.now() < stalePeriod || publishTime < s.now()-stalePeriod {
				return nil, ErrStalePrice
			}
			normalizedPrice := oracleFeed.Pyth.PythState[i].Price
			if normalizedPrice.Sign() <= 0 {
				return nil, ErrInvalidRate
			}
			isNormalizerExpoNeg := oracleFeed.Pyth.PythState[i].Expo.Sign() < 0
			normalizer := new(uint256.Int).Exp(u256.U10, new(uint256.Int).Abs(oracleFeed.Pyth.PythState[i].Expo))

			if oracleFeed.Pyth.IsMultiplied[i] == 1 && isNormalizerExpoNeg {
				price.MulDivOverflow(price, normalizedPrice, normalizer)
			} else if oracleFeed.Pyth.IsMultiplied[i] == 1 && !isNormalizerExpoNeg {
				price.Mul(price.Mul(price, normalizedPrice), normalizer)
			} else if oracleFeed.Pyth.IsMultiplied[i] == 0 && isNormalizerExpoNeg {
				price.MulDivOverflow(price, normalizer, normalizedPrice)
			} else {
				price.Div(price, new(uint256.Int).Mul(normalizedPrice, normalizer))
			}
		}
		return price, nil
	case MAX:
		return oracleFeed.Max, nil
	case MORPHO_ORACLE:
		if !oracleFeed.IsMorpho {
			return nil, ErrInvalidOracle
		}
		return new(uint256.Int).Div(oracleFeed.Morpho.Price, oracleFeed.Morpho.NormalizationFactor), nil
	default:
		return baseValue, nil
	}
}

func (s *PoolSimulator) _quoteAmount(quoteType OracleQuoteType, baseValue *uint256.Int) *uint256.Int {
	if quoteType == UNIT {
		return newBASE18()
	}
	return baseValue
}

func (s *PoolSimulator) CanSwapFrom(address string) []string { return s.CanSwapTo(address) }

func (s *PoolSimulator) CanSwapTo(address string) []string {
	tokenIndex := s.GetTokenIndex(address)
	if tokenIndex < 0 || len(s.Info.Tokens) < 2 {
		return nil
	}
	if tokenIndex == len(s.Info.Tokens)-1 { // agToken
		return s.Info.Tokens[:len(s.Info.Tokens)-1]
	}
	return []string{s.Info.Tokens[len(s.Info.Tokens)-1]}
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	clone := *s
	clone.Transmuter.Collaterals = make(map[string]CollateralState, len(s.Transmuter.Collaterals))
	for addr, collat := range s.Transmuter.Collaterals {
		if collat.NormalizedStables != nil {
			collat.NormalizedStables = new(uint256.Int).Set(collat.NormalizedStables)
		}
		if collat.StablecoinsIssued != nil {
			collat.StablecoinsIssued = new(uint256.Int).Set(collat.StablecoinsIssued)
		}
		if collat.StablecoinsFromCollateral != nil {
			collat.StablecoinsFromCollateral = new(uint256.Int).Set(collat.StablecoinsFromCollateral)
		}
		if collat.Balance != nil {
			collat.Balance = new(uint256.Int).Set(collat.Balance)
		}
		clone.Transmuter.Collaterals[addr] = collat
	}
	if s.Transmuter.TotalStablecoinIssued != nil {
		clone.Transmuter.TotalStablecoinIssued = new(uint256.Int).Set(s.Transmuter.TotalStablecoinIssued)
	}
	if s.Transmuter.Normalizer != nil {
		clone.Transmuter.Normalizer = new(uint256.Int).Set(s.Transmuter.Normalizer)
	}
	if s.Transmuter.NormalizedStables != nil {
		clone.Transmuter.NormalizedStables = new(uint256.Int).Set(s.Transmuter.NormalizedStables)
	}
	return &clone
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenAmountOut.Token
	amountIn := uint256.MustFromBig(params.TokenAmountIn.Amount)
	amountOut := uint256.MustFromBig(params.TokenAmountOut.Amount)

	isMint := tokenOut == s.Info.Tokens[len(s.Info.Tokens)-1]
	collateral := lo.Ternary(isMint, tokenIn, tokenOut)

	if s.Transmuter.Normalizer == nil {
		// Legacy snapshot: additive deltas on the denormalized per-collateral issuance
		// (StablecoinsFromCollateral; StablecoinsIssued holds the total in pre-change snapshots).
		// NormalizedStables is in normalized units with an untracked normalizer, so it is neither
		// read nor written on this path.
		c := s.Transmuter.Collaterals[collateral]
		if !isMint {
			c.StablecoinsFromCollateral.Sub(c.StablecoinsFromCollateral, amountIn)
			s.Transmuter.TotalStablecoinIssued.Sub(s.Transmuter.TotalStablecoinIssued, amountIn)
			c.Balance.Sub(c.Balance, amountOut)
		} else {
			c.StablecoinsFromCollateral.Add(c.StablecoinsFromCollateral, amountOut)
			s.Transmuter.TotalStablecoinIssued.Add(s.Transmuter.TotalStablecoinIssued, amountOut)
			c.Balance.Add(c.Balance, amountIn)
		}
		return
	}

	collat := s.Transmuter.Collaterals[collateral]
	normalizer := s.Transmuter.Normalizer

	// Swapper.sol _swap: mint changeAmount = amountOut.mulDiv(BASE_27, normalizer, Ceil), burn
	// changeAmount = amountIn * BASE_27 / normalizer (floor). Both move the normalized issuance
	// counters; the denormalized mirrors are rederived exactly as the on-chain getters do.
	var changeAmount *uint256.Int
	if isMint {
		changeAmount = u256.MulDivUp(new(uint256.Int), amountOut, BASE_27, normalizer)
		collat.NormalizedStables.Add(collat.NormalizedStables, changeAmount)
		s.Transmuter.NormalizedStables.Add(s.Transmuter.NormalizedStables, changeAmount)
		collat.Balance.Add(collat.Balance, amountIn)
	} else {
		changeAmount = new(uint256.Int).Div(new(uint256.Int).Mul(amountIn, BASE_27), normalizer)
		collat.NormalizedStables.Sub(collat.NormalizedStables, changeAmount)
		s.Transmuter.NormalizedStables.Sub(s.Transmuter.NormalizedStables, changeAmount)
		collat.Balance.Sub(collat.Balance, amountOut)
	}
	// Denormalized mirrors as getIssuedByCollateral returns them: (per collateral, total).
	collat.StablecoinsFromCollateral = new(uint256.Int).Div(
		new(uint256.Int).Mul(collat.NormalizedStables, normalizer), BASE_27)
	s.Transmuter.TotalStablecoinIssued = new(uint256.Int).Div(
		new(uint256.Int).Mul(s.Transmuter.NormalizedStables, normalizer), BASE_27)
	collat.StablecoinsIssued = new(uint256.Int).Set(s.Transmuter.TotalStablecoinIssued)
	s.Transmuter.Collaterals[collateral] = collat
}
