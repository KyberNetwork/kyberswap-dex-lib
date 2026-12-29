package bancorv21

import (
	"fmt"
	"strings"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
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

	// Rely on PoolTracker-populated entityPool.Tokens so stale pre-filter Redis snapshots
	// (with Tokens == nil and unfiltered legacy converters) are never routed prematurely.
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:                       sim,
		gas:                       defaultGas,
		innerPoolByAnchor:         extra.InnerPoolByAnchor,
		anchorsByConvertibleToken: extra.AnchorsByConvertibleToken,
		tokensByLpAddress:         extra.TokensByLpAddress,
		anchorTokenPathFinder:     BancorTokenAddress,
		wrappedNative:             strings.ToLower(valueobject.WrappedNativeMap[valueobject.ChainIDEthereum]),
		nativeAddr:                strings.ToLower(valueobject.NativeAddress),
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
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

// crossReserveTargetAmount calculates the target amount in a cross-reserve operation.
// reference: https://github.com/bancorprotocol/contracts-solidity/blob/dc378ab9d57d1b4a41dfa95fc5142fac2f4ee307/contracts/converter/types/standard-pool/StandardPoolConverter.sol#L1082
func crossReserveTargetAmount(sourceReserveBalance, targetReserveBalance, sourceAmount *uint256.Int) (*uint256.Int, error) {
	// Ensure that both source and target reserve balances are greater than 0
	if sourceReserveBalance.IsZero() || targetReserveBalance.IsZero() {
		return nil, ErrInvalidReserve
	}

	// targetReserveBalance * sourceAmount / (sourceReserveBalance + sourceAmount), reverting like SafeMath
	var numerator, denominator uint256.Int
	_, mulOverflow := numerator.MulOverflow(targetReserveBalance, sourceAmount)
	_, addOverflow := denominator.AddOverflow(sourceReserveBalance, sourceAmount)
	if mulOverflow || addOverflow {
		return nil, ErrMathOverflow
	}

	return new(uint256.Int).Div(&numerator, &denominator), nil
}

// calculateFee returns targetAmount * conversionFee / PPM_RESOLUTION
// ref: https://github.com/bancorprotocol/contracts-solidity/blob/dc378ab9d57d1b4a41dfa95fc5142fac2f4ee307/contracts/converter/types/standard-pool/StandardPoolConverter.sol#L450
func calculateFee(targetAmount *uint256.Int, conversionFee uint64) (*uint256.Int, error) {
	var fee uint256.Int
	if _, overflow := fee.MulOverflow(targetAmount, fee.SetUint64(conversionFee)); overflow {
		return nil, ErrMathOverflow
	}
	return fee.Div(&fee, ppmResolution), nil
}

func targetAmountAndFee(sourceBalance, targetBalance, sourceAmount *uint256.Int,
	conversionFee uint64) (*uint256.Int, *uint256.Int, error) {
	targetAmount, err := crossReserveTargetAmount(sourceBalance, targetBalance, sourceAmount)
	if err != nil {
		return nil, nil, err
	}
	fee, err := calculateFee(targetAmount, conversionFee)
	if err != nil {
		return nil, nil, err
	}
	if _, underflow := targetAmount.SubOverflow(targetAmount, fee); underflow {
		return nil, nil, ErrMathOverflow
	}
	return targetAmount, fee, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var (
		tokenAmountIn = param.TokenAmountIn
		tokenOut      = param.TokenOut
	)

	if tokenAmountIn.Amount.IsZero() {
		return nil, ErrInvalidAmount
	}
	if strings.EqualFold(tokenAmountIn.Token, tokenOut) {
		return nil, ErrInvalidToken
	}

	path := s.findPath(tokenAmountIn.Token, tokenOut)
	if len(path) == 0 {
		return nil, ErrInvalidPath
	}
	amounts, err := s.rateByPath(path, tokenAmountIn.Amount.Clone())
	if err != nil {
		return nil, err
	}
	outAmount := amounts[len(amounts)-1]
	if outAmount.IsZero() {
		return nil, ErrInvalidAmount
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *outAmount},
		Gas:            s.gas.Swap,
		SwapInfo:       SwapInfo{ConversionPath: path, amounts: amounts},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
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
				"poolAddress": s.Info.Address,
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
				"poolAddress": s.Info.Address,
			}).Errorf("path contains invalid token")
			return
		}

		var oldReserveIn, oldReserveOut uint256.Int
		if oldReserveIn.SetFromDecimal(p.Reserves[indexIn]) != nil ||
			oldReserveOut.SetFromDecimal(p.Reserves[indexOut]) != nil {
			logger.WithFields(logger.Fields{
				"poolAddress": s.Info.Address,
			}).Errorf("failed to parse reserve")
			return
		}
		if oldReserveOut.Cmp(info.amounts[i/2]) < 0 {
			logger.WithFields(logger.Fields{
				"poolAddress": s.Info.Address,
			}).Errorf("insufficient reserve for swap output")
			return
		}

		updates = append(updates, hopUpdate{
			pool:     p,
			indexIn:  indexIn,
			indexOut: indexOut,
			newIn:    oldReserveIn.Add(&oldReserveIn, info.amounts[i/2-1]).Dec(),
			newOut:   oldReserveOut.Sub(&oldReserveOut, info.amounts[i/2]).Dec(),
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

func (s *PoolSimulator) totalTokenReserve(token string) *uint256.Int {
	var total, r uint256.Int
	for _, anc := range s.anchorsByConvertibleToken[token] {
		p := s.innerPoolByAnchor[anc]
		if p == nil {
			continue
		}
		for i, tok := range p.Tokens {
			if tok != nil && tok.Address == token && i < len(p.Reserves) {
				if r.SetFromDecimal(p.Reserves[i]) == nil {
					total.Add(&total, &r)
				}
			}
		}
	}
	return &total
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
func (s *PoolSimulator) getReturn(anchor, sourceToken, targetToken string, sourceAmount *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	var (
		sourceReserve, targetReserve uint256.Int
	)

	p, exist := s.innerPoolByAnchor[anchor]
	if !exist {
		return nil, nil, ErrInvalidAnchor
	}
	tokenIndexFrom := -1

	for i, token := range p.Tokens {
		if token.Address == sourceToken {
			tokenIndexFrom = i
			if sourceReserve.SetFromDecimal(p.Reserves[i]) != nil {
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
			if targetReserve.SetFromDecimal(p.Reserves[i]) != nil {
				return nil, nil, ErrInvalidReserve
			}
			break
		}
	}
	if tokenIndexTo < 0 {
		return nil, nil, ErrInvalidToken
	}

	amountOut, fee, err := targetAmountAndFee(&sourceReserve, &targetReserve, sourceAmount, uint64(p.SwapFee))
	if err != nil {
		return nil, nil, err
	}

	return amountOut, fee, nil
}

// rateByPath retains the input and each hop output for reserve updates.
// https://github.com/bancorprotocol/contracts-solidity/blob/c6e79a330a1c3f97df3fb3d02925886eba98259d/contracts/BancorNetwork.sol#L100
func (s *PoolSimulator) rateByPath(path []string, sourceAmount *uint256.Int) ([]*uint256.Int, error) {
	var err error
	// Verify that the number of elements is larger than 2 and odd.
	if len(path) <= 2 || len(path)%2 != 1 {
		return nil, fmt.Errorf("ERR_INVALID_PATH")
	}

	amounts := make([]*uint256.Int, len(path)/2+1)
	amounts[0] = sourceAmount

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
