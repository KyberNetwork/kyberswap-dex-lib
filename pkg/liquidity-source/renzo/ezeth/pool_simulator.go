package ezeth

import (
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim

	paused bool

	// OperatorDelegator https://etherscan.io/address/0x78524beeac12368e600457478738c233f436e9f6
	// StrategyManager https://etherscan.io/address/0x858646372CC42E1A627fcE94aa7A7033e7CF075A
	strategyManagerPaused bool

	collateralTokenIndex map[string]int

	// RestakeManager.calculateTVLs
	operatorDelegatorTokenTVLs [][]*uint256.Int
	operatorDelegatorTVLs      []*uint256.Int
	totalTVL                   *uint256.Int

	// RestakeManager.chooseOperatorDelegatorForDeposit
	operatorDelegatorAllocations []*uint256.Int

	// OperatorDelegator.tokenStrategyMapping
	tokenStrategyMapping []map[string]bool

	// ezETH.totalSupply
	totalSupply *uint256.Int

	// renzoOracle.tokenOracleLookup
	tokenOracleLookup map[string]Oracle

	collateralTokenTvlLimits map[string]*uint256.Int

	// quoteAt is the indexing clock (snapshot time); 0 means the wall clock.
	quoteAt int64
}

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

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:                          sim,
		paused:                       extra.Paused,
		strategyManagerPaused:        extra.StrategyManagerPaused,
		collateralTokenIndex:         extra.CollateralTokenIndex,
		operatorDelegatorTokenTVLs:   extra.OperatorDelegatorTokenTVLs,
		operatorDelegatorTVLs:        extra.OperatorDelegatorTVLs,
		totalTVL:                     extra.TotalTVL,
		operatorDelegatorAllocations: extra.OperatorDelegatorAllocations,
		tokenStrategyMapping:         extra.TokenStrategyMapping,
		totalSupply:                  extra.TotalSupply,
		tokenOracleLookup:            extra.TokenOracleLookup,
		collateralTokenTvlLimits:     extra.CollateralTokenTvlLimits,
	}, nil
}

// now is the quote clock: the indexing snapshot time when set, else the wall clock.
func (s *PoolSimulator) now() int64 {
	if s.quoteAt > 0 {
		return s.quoteAt
	}
	return time.Now().Unix()
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	// NOTE: only support deposit and get back ezETH
	if param.TokenOut != s.Info.Tokens[0] {
		return nil, ErrInvalidTokenOut
	}

	var (
		amountOut *uint256.Int
		tvlAdded  *uint256.Int
		err       error
	)

	amountIn := param.TokenAmountIn.Amount
	if param.TokenAmountIn.Token == WETH {
		tvlAdded = &amountIn
		amountOut, err = s.depositETH(tvlAdded)
	} else {
		amountOut, tvlAdded, err = s.deposit(param.TokenAmountIn.Token, &amountIn)
	}

	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: *amountOut},
		SwapInfo:       SwapInfo{TVLAdded: tvlAdded},
	}, nil
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	if address != s.Info.Tokens[0] {
		return []string{}
	}

	result := make([]string, 0, len(s.Info.Tokens))
	var tokenIndex = s.GetTokenIndex(address)
	for i := 0; i < len(s.Info.Tokens); i++ {
		if i != tokenIndex {
			result = append(result, s.Info.Tokens[i])
		}
	}

	return result
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	if address == s.Info.Tokens[0] {
		return []string{}
	}

	return []string{s.Info.Tokens[0]}
}

func (s *PoolSimulator) UpdateState(param pool.UpdateStateParams) {
	info, ok := param.SwapInfo.(SwapInfo)
	if !ok {
		return
	}

	s.totalTVL.Add(s.totalTVL, info.TVLAdded)
	s.totalSupply.Add(s.totalSupply, &param.TokenAmountOut.Amount)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.totalTVL = new(uint256.Int).Set(s.totalTVL)
	cloned.totalSupply = new(uint256.Int).Set(s.totalSupply)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber:    s.Info.BlockNumber,
		RestakeManager: RestakeManager,
		EzETH:          EzEthToken,
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

func (s *PoolSimulator) depositETH(amountIn *uint256.Int) (*uint256.Int, error) {
	return s.calculateMintAmount(s.totalTVL, amountIn, s.totalSupply)
}

// deposit returns the ezETH minted and the collateral value added to totalTVL.
func (s *PoolSimulator) deposit(collateralToken string, amount *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	tokenIndex, ok := s.collateralTokenIndex[collateralToken]
	if !ok {
		return nil, nil, ErrInvalidCollateral
	}

	collateralTokenValue, err := s.lookupTokenValue(collateralToken, amount)
	if err != nil {
		return nil, nil, err
	}

	if !s.collateralTokenTvlLimits[collateralToken].IsZero() {
		odLength := len(s.operatorDelegatorTVLs)

		var currentTokenTVL uint256.Int
		for i := range odLength {
			currentTokenTVL.Add(&currentTokenTVL, s.operatorDelegatorTokenTVLs[i][tokenIndex])
		}

		if currentTokenTVL.Add(&currentTokenTVL, collateralTokenValue).Cmp(s.collateralTokenTvlLimits[collateralToken]) > 0 {
			return nil, nil, ErrMaxTokenTVLReached
		}
	}

	if err := s.checkAbleToDeposit(collateralToken, amount); err != nil {
		return nil, nil, err
	}

	amountOut, err := s.calculateMintAmount(
		s.totalTVL,
		collateralTokenValue,
		s.totalSupply,
	)
	if err != nil {
		return nil, nil, err
	}

	return amountOut, collateralTokenValue, nil
}

// calculateMintAmount: renzoOracle.calculateMintAmount
func (s *PoolSimulator) calculateMintAmount(
	currentValueInProtocol *uint256.Int,
	newValueAdded *uint256.Int,
	existingEzETHSupply *uint256.Int,
) (*uint256.Int, error) {
	if currentValueInProtocol.IsZero() || existingEzETHSupply.IsZero() {
		return newValueAdded, nil
	}

	var mintAmount uint256.Int
	if _, overflow := mintAmount.MulDivOverflow(existingEzETHSupply, newValueAdded, currentValueInProtocol); overflow {
		return nil, number.ErrOverflow
	}

	if mintAmount.IsZero() {
		return nil, ErrInvalidTokenAmount
	}

	return &mintAmount, nil
}

// lookupTokenValue: renzoOracle.lookupTokenValue
func (s *PoolSimulator) lookupTokenValue(
	token string,
	value *uint256.Int,
) (*uint256.Int, error) {
	oracle, ok := s.tokenOracleLookup[token]
	if !ok {
		return nil, ErrOracleNotFound
	}

	price, timestamp := oracle.LatestRoundData()

	if int64(timestamp.Uint64()) < s.now()-MAX_TIME_WINDOW {
		return nil, ErrOracleExpired
	}

	if price.Sign() <= 0 {
		return nil, ErrInvalidOraclePrice
	}

	var result uint256.Int
	if _, overflow := result.MulDivOverflow(value, (*uint256.Int)(price), SCALE_FACTOR); overflow {
		return nil, number.ErrOverflow
	}

	return &result, nil
}

func (s *PoolSimulator) checkAbleToDeposit(collateralToken string, amount *uint256.Int) error {
	if s.strategyManagerPaused {
		return ErrStrategyManagerPaused
	}

	operatorDelegatorIndex, err := s.chooseOperatorDelegatorForDeposit()
	if err != nil {
		return err
	}

	if operatorDelegatorIndex >= len(s.tokenStrategyMapping) {
		return ErrRevertNotFound
	}

	tokenStrategyMapping := s.tokenStrategyMapping[operatorDelegatorIndex]
	if _, exist := tokenStrategyMapping[collateralToken]; !exist {
		return ErrRevertInvalidZeroInput
	}
	if amount.IsZero() {
		return ErrRevertInvalidZeroInput
	}

	return nil
}

// chooseOperatorDelegatorForDeposit: RestakeManager.chooseOperatorDelegatorForDeposit.
// Returns the index instead of the address of the chosen operator delegator.
func (s *PoolSimulator) chooseOperatorDelegatorForDeposit() (int, error) {
	if len(s.operatorDelegatorAllocations) == 0 {
		return 0, ErrRevertNotFound
	}
	if len(s.operatorDelegatorAllocations) == 1 {
		return 0, nil
	}

	var operatorDelegatorAllocationValue uint256.Int
	for i := 0; i < len(s.operatorDelegatorTVLs); i++ {
		if _, overflow := operatorDelegatorAllocationValue.MulDivOverflow(
			s.operatorDelegatorAllocations[i],
			s.totalTVL,
			big256.UBasisPoint,
		); overflow {
			return 0, number.ErrOverflow
		}

		if s.operatorDelegatorTVLs[i].Lt(&operatorDelegatorAllocationValue) {
			return i, nil
		}
	}

	// Default to the first operator delegator
	return 0, nil
}
