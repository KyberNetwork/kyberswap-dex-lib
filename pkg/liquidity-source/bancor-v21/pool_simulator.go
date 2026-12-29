package bancorv21

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/integer"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Pool
	gas                       Gas
	innerPoolByAnchor         map[string]*entity.Pool
	anchorsByConvertibleToken map[string][]string
	tokensByLpAddress         map[string][]string
	anchorTokenPathFinder     string
	wrappedNative             string
	nativeAddr                string
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	wrappedNative := strings.ToLower(valueobject.WrappedNativeMap[valueobject.ChainIDEthereum])
	nativeAddr := strings.ToLower(valueobject.NativeAddress)

	// Rely on PoolTracker-populated entityPool.Tokens so stale pre-filter Redis snapshots
	// (with Tokens == nil and unfiltered legacy converters) are never routed prematurely.
	tokens := lo.Map(entityPool.Tokens, func(item *entity.PoolToken, _ int) string {
		if item == nil {
			return ""
		}
		return strings.ToLower(item.Address)
	})
	reserves := lo.Map(entityPool.Reserves, func(item string, _ int) *big.Int { return bignumber.NewBig(item) })

	return &PoolSimulator{
		Pool: pool.Pool{
			Info: pool.PoolInfo{
				Address:     entityPool.Address,
				Exchange:    entityPool.Exchange,
				Type:        entityPool.Type,
				Tokens:      tokens,
				Reserves:    reserves,
				BlockNumber: entityPool.BlockNumber,
			},
		},
		gas:                       defaultGas,
		innerPoolByAnchor:         extra.InnerPoolByAnchor,
		anchorsByConvertibleToken: extra.AnchorsByConvertibleToken,
		tokensByLpAddress:         extra.TokensByLpAddress,
		anchorTokenPathFinder:     BancorTokenAddress,
		wrappedNative:             wrappedNative,
		nativeAddr:                nativeAddr,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	if s.innerPoolByAnchor != nil {
		cloned.innerPoolByAnchor = make(map[string]*entity.Pool, len(s.innerPoolByAnchor))
		for k, v := range s.innerPoolByAnchor {
			if v == nil {
				continue
			}
			pCopy := *v
			if v.Reserves != nil {
				pCopy.Reserves = make(entity.PoolReserves, len(v.Reserves))
				copy(pCopy.Reserves, v.Reserves)
			}
			cloned.innerPoolByAnchor[k] = &pCopy
		}
	}
	return &cloned
}

// crossReserveTargetAmount calculates the target amount in a cross-reserve operation
// using big integers for arbitrary precision arithmetic.
// reference: https://github.com/bancorprotocol/contracts-solidity/blob/dc378ab9d57d1b4a41dfa95fc5142fac2f4ee307/contracts/converter/types/standard-pool/StandardPoolConverter.sol#L1082
func crossReserveTargetAmount(sourceReserveBalance, targetReserveBalance, sourceAmount *big.Int) (*big.Int, error) {
	// Ensure that both source and target reserve balances are greater than 0
	if sourceReserveBalance.Cmp(bignumber.ZeroBI) != 1 || targetReserveBalance.Cmp(bignumber.ZeroBI) != 1 {
		return nil, ErrInvalidReserve
	}

	// Perform the calculation: targetReserveBalance * sourceAmount / (sourceReserveBalance + sourceAmount)
	numerator := new(big.Int).Mul(targetReserveBalance, sourceAmount)
	denominator := new(big.Int).Add(sourceReserveBalance, sourceAmount)
	result := new(big.Int).Div(numerator, denominator)

	return result, nil
}

// getAmountOut calculates the amount of tokenOut to receive for a given amount of tokenIn
// ref: https://github.com/bancorprotocol/contracts-solidity/blob/dc378ab9d57d1b4a41dfa95fc5142fac2f4ee307/contracts/converter/types/standard-pool/StandardPoolConverter.sol#L450
func calculateFee(targetAmount *big.Int, conversionFee *big.Int) *big.Int {
	// Assuming PPM_RESOLUTION is a constant

	// Convert PPM_RESOLUTION to big.Int
	ppmResolution := big.NewInt(PPM_RESOLUTION)

	// Calculate targetAmount * ConversionFee
	numerator := new(big.Int).Mul(targetAmount, conversionFee)

	// Calculate the fee: (targetAmount * ConversionFee) / PPM_RESOLUTION
	fee := new(big.Int).Div(numerator, ppmResolution)

	return fee
}

func targetAmountAndFee(sourceToken, targetToken string, sourceBalance, targetBalance, sourceAmount, conversionFee *big.Int) (*big.Int, *big.Int, error) {
	targetAmount, err := crossReserveTargetAmount(sourceBalance, targetBalance, sourceAmount)
	if err != nil {
		return nil, nil, err
	}
	fee := calculateFee(targetAmount, conversionFee)
	targetAmount = targetAmount.Sub(targetAmount, fee)
	return targetAmount, fee, nil
}

func (s *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	var (
		tokenAmountIn = param.TokenAmountIn
		tokenOut      = param.TokenOut
	)

	if tokenAmountIn.Amount == nil || tokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}
	if strings.EqualFold(tokenAmountIn.Token, tokenOut) {
		return nil, ErrInvalidToken
	}

	path := s.findPath(tokenAmountIn.Token, tokenOut)
	if len(path) == 0 {
		return nil, ErrInvalidPath
	}
	amounts, err := s.rateByPath(path, tokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	outAmount := amounts[len(amounts)-1]
	if outAmount == nil || outAmount.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: outAmount},
		// NOTE: we don't use fee to update balance so that we don't need to calculate it. I put it number.Zero to avoid null pointer exception
		Fee:      &pool.TokenAmount{Token: tokenAmountIn.Token, Amount: integer.Zero()},
		Gas:      s.gas.Swap,
		SwapInfo: SwapInfo{ConversionPath: path, amounts: amounts},
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok || len(info.ConversionPath) != 2*len(info.amounts)-1 {
		logger.Errorf("invalid Bancor swap info for %s", s.Info.Address)
		return
	}
	path := info.ConversionPath

	type hopUpdate struct {
		pool     *entity.Pool
		indexIn  int
		indexOut int
		newIn    string
		newOut   string
	}
	updates := make([]hopUpdate, 0, len(path)/2)

	for i := 2; i < len(path); i += 2 {
		sourceToken := path[i-2]
		anchor := path[i-1]
		targetToken := path[i]
		p, exist := s.innerPoolByAnchor[anchor]
		if !exist || p == nil {
			logger.WithFields(logger.Fields{
				"poolAddress": s.Pool.Info.Address,
			}).Errorf("path contains invalid anchor")
			return
		}

		indexIn := -1
		indexOut := -1
		for j, token := range p.Tokens {
			if token == nil {
				continue
			}
			if token.Address == sourceToken {
				indexIn = j
			}
			if token.Address == targetToken {
				indexOut = j
			}
		}
		if indexIn < 0 || indexOut < 0 || indexIn >= len(p.Reserves) || indexOut >= len(p.Reserves) {
			logger.WithFields(logger.Fields{
				"poolAddress": s.Pool.Info.Address,
			}).Errorf("path contains invalid token")
			return
		}

		oldReserveIn, ok := new(big.Int).SetString(p.Reserves[indexIn], 10)
		if !ok {
			logger.WithFields(logger.Fields{
				"poolAddress": s.Pool.Info.Address,
			}).Errorf("failed to parse reserve")
			return
		}
		oldReserveOut, ok := new(big.Int).SetString(p.Reserves[indexOut], 10)
		if !ok {
			logger.WithFields(logger.Fields{
				"poolAddress": s.Pool.Info.Address,
			}).Errorf("failed to parse reserve")
			return
		}
		if oldReserveOut.Cmp(info.amounts[i/2]) < 0 {
			logger.WithFields(logger.Fields{
				"poolAddress": s.Pool.Info.Address,
			}).Errorf("insufficient reserve for swap output")
			return
		}

		updates = append(updates, hopUpdate{
			pool:     p,
			indexIn:  indexIn,
			indexOut: indexOut,
			newIn:    new(big.Int).Add(oldReserveIn, info.amounts[i/2-1]).String(),
			newOut:   new(big.Int).Sub(oldReserveOut, info.amounts[i/2]).String(),
		})
	}

	for _, u := range updates {
		u.pool.Reserves[u.indexIn] = u.newIn
		u.pool.Reserves[u.indexOut] = u.newOut
	}
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMetaInner{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	path := s.findPath(tokenIn, tokenOut)
	return len(path) > 0 && strings.EqualFold(path[0], valueobject.NativeAddress)
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	path := s.findPath(tokenIn, tokenOut)
	return len(path) > 0 && strings.EqualFold(path[len(path)-1], valueobject.NativeAddress)
}

func (s *PoolSimulator) totalTokenReserve(token string) *big.Int {
	total := new(big.Int)
	for _, anc := range s.anchorsByConvertibleToken[token] {
		p := s.innerPoolByAnchor[anc]
		if p == nil {
			continue
		}
		for i, tok := range p.Tokens {
			if tok != nil && tok.Address == token && i < len(p.Reserves) {
				if r, ok := new(big.Int).SetString(p.Reserves[i], 10); ok {
					total.Add(total, r)
				}
			}
		}
	}
	return total
}

func (s *PoolSimulator) toBancorToken(token string) string {
	token = strings.ToLower(token)
	wrapped := s.wrappedNative
	if wrapped == "" {
		wrapped = strings.ToLower(valueobject.WrappedNativeMap[valueobject.ChainIDEthereum])
	}
	native := s.nativeAddr
	if native == "" {
		native = strings.ToLower(valueobject.NativeAddress)
	}
	if token == wrapped && len(s.anchorsByConvertibleToken[native]) > 0 {
		if len(s.anchorsByConvertibleToken[wrapped]) == 0 ||
			s.totalTokenReserve(native).Cmp(s.totalTokenReserve(wrapped)) > 0 {
			return native
		}
	}
	return token
}

// Simulates the _getExtendedArray Solidity function
func getExtendedArray(item0, item1 string, array []string) []string {
	newArray := make([]string, 2+len(array))
	newArray[0] = item0
	newArray[1] = item1
	copy(newArray[2:], array)
	return newArray
}

// getInitialArray creates a new slice containing a single Ethereum address.
func getInitialArray(item string) []string {
	newArray := make([]string, 1)
	newArray[0] = item

	return newArray
}

// getPartialArray extracts the prefix of a given slice of Ethereum addresses.
func getPartialArray(array []string, length uint) []string {
	// Ensure length does not exceed the length of the input slice
	if length > uint(len(array)) {
		length = uint(len(array))
	}

	newArray := make([]string, length)
	for i := 0; i < int(length); i++ {
		newArray[i] = array[i]
	}

	return newArray
}

// findPath
func (s *PoolSimulator) findPath(sourceToken string, targetToken string) []string {
	src := s.toBancorToken(sourceToken)
	dst := s.toBancorToken(targetToken)
	if src == dst {
		return nil
	}
	sourcePath := s.getPath(src, make(map[string]bool))
	targetPath := s.getPath(dst, make(map[string]bool))
	return getShortestPath(sourcePath, targetPath)
}

// getPath
// ref: https://github.com/bancorprotocol/contracts-solidity/blob/c6e79a330a1c3f97df3fb3d02925886eba98259d/contracts/ConversionPathFinder.sol#L61
func (s *PoolSimulator) getPath(reserveToken string, visited map[string]bool) []string {
	if reserveToken == s.anchorTokenPathFinder {
		return getInitialArray(reserveToken)
	}
	if visited[reserveToken] {
		return nil
	}
	visited[reserveToken] = true

	anchors := s.anchorsByConvertibleToken[reserveToken]
	for _, anchor := range anchors {
		tokens := s.tokensByLpAddress[anchor]
		for i := range tokens {
			connectorToken := tokens[i]
			if connectorToken != reserveToken {
				path := s.getPath(connectorToken, visited)
				if len(path) > 0 {
					return getExtendedArray(reserveToken, anchor, path)
				}
			}
		}
	}

	return []string{}
}

// getShortestPath merges two paths with a common suffix into one, while avoiding the copy function for specific parts as requested.
// https://github.com/bancorprotocol/contracts-solidity/blob/c6e79a330a1c3f97df3fb3d02925886eba98259d/contracts/ConversionPathFinder.sol#L98
func getShortestPath(sourcePath []string, targetPath []string) []string {
	if len(sourcePath) > 0 && len(targetPath) > 0 {
		i := len(sourcePath)
		j := len(targetPath)
		for i > 0 && j > 0 && sourcePath[i-1] == targetPath[j-1] {
			i--
			j--
		}

		path := make([]string, i+j+1)
		for m := 0; m <= i; m++ {
			path[m] = sourcePath[m]
		}
		for n := j; n > 0; n-- {
			path[len(path)-n] = targetPath[n-1]
		}

		length := 0
		for p := 0; p < len(path); p++ {
			for q := p + 2; q < len(path)-(p%2); q += 2 {
				if path[p] == path[q] {
					p = q
				}
			}
			path[length] = path[p]
			length++
		}

		return getPartialArray(path, uint(length))
	}

	return []string{}
}

// getReturn calculates the amount of tokenOut to receive for a given amount of tokenIn
// https://github.com/bancorprotocol/contracts-solidity/blob/dc378ab9d57d1b4a41dfa95fc5142fac2f4ee307/contracts/converter/types/standard-pool/StandardPoolConverter.sol#L1255
func (s *PoolSimulator) getReturn(anchor, sourceToken, targetToken string, sourceAmount *big.Int) (*big.Int, *big.Int, error) {
	var (
		ok                           bool
		sourceReserve, targetReserve *big.Int
	)

	p, exist := s.innerPoolByAnchor[anchor]
	if !exist {
		return nil, nil, ErrInvalidAnchor
	}
	tokenIndexFrom := -1

	for i, token := range p.Tokens {
		if token.Address == sourceToken {
			tokenIndexFrom = i
			sourceReserve, ok = new(big.Int).SetString(p.Reserves[i], 10)
			if !ok {
				return nil, nil, ErrInvalidReserve
			}
			break
		}
	}
	if tokenIndexFrom < 0 {
		return nil, nil, ErrInvalidToken
	}

	tokenIndexTo := -1
	for i, token := range p.Tokens {
		if token.Address == targetToken {
			tokenIndexTo = i
			targetReserve, ok = new(big.Int).SetString(p.Reserves[i], 10)
			if !ok {
				return nil, nil, ErrInvalidReserve
			}
			break
		}
	}
	if tokenIndexTo < 0 {
		return nil, nil, ErrInvalidToken
	}

	conversionFee := new(big.Int).SetInt64(int64(p.SwapFee))

	amountOut, fee, err := targetAmountAndFee(sourceToken, targetToken, sourceReserve, targetReserve, sourceAmount, conversionFee)
	if err != nil {
		return nil, nil, err
	}

	return amountOut, fee, nil
}

// rateByPath retains the input and each hop output for reserve updates.
// https://github.com/bancorprotocol/contracts-solidity/blob/c6e79a330a1c3f97df3fb3d02925886eba98259d/contracts/BancorNetwork.sol#L100
func (s *PoolSimulator) rateByPath(path []string, sourceAmount *big.Int) ([]*big.Int, error) {
	var err error
	// Verify that the number of elements is larger than 2 and odd.
	if len(path) <= 2 || len(path)%2 != 1 {
		return nil, fmt.Errorf("ERR_INVALID_PATH")
	}

	amounts := make([]*big.Int, len(path)/2+1)
	amounts[0] = new(big.Int).Set(sourceAmount)

	// Iterate over the conversion path.
	for i := 2; i < len(path); i += 2 {
		sourceToken := path[i-2]
		anchor := path[i-1]
		targetToken := path[i]
		amounts[i/2], _, err = s.getReturn(anchor, sourceToken, targetToken, amounts[i/2-1])
		if err != nil {
			return nil, err
		}
	}

	return amounts, nil
}
