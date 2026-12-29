package nadfun

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim

	isLocked    bool
	isGraduated bool

	virtualNative *uint256.Int
	virtualToken  *uint256.Int

	realNativeReserves *uint256.Int
	realTokenReserves  *uint256.Int

	k           *uint256.Int
	targetToken *uint256.Int

	protocolFee *uint256.Int

	router string
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim: sim,

		isLocked:    extra.IsLocked,
		isGraduated: extra.IsGraduated,

		virtualNative: extra.VirtualNative,
		virtualToken:  extra.VirtualToken,

		realNativeReserves: big256.New(entityPool.Reserves[0]),
		realTokenReserves:  big256.New(entityPool.Reserves[1]),

		k:           extra.K,
		targetToken: extra.TargetToken,

		protocolFee: extra.ProtocolFee,

		router: staticExtra.Router,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	if s.isLocked {
		return nil, ErrPoolLocked
	}

	if s.isGraduated {
		return nil, ErrPoolGraduated
	}

	amountIn := &tokenAmountIn.Amount

	var (
		amountOut *uint256.Int
		gas       int64
		si        *SwapInfo
		err       error
	)

	isBuy := indexIn == 0
	if isBuy {
		amountOut, si, gas, err = s.buy(amountIn)
	} else {
		amountOut, si, gas, err = s.sell(amountIn)
	}
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            gas,
		SwapInfo:       si,
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut, tokenIn := params.TokenAmountOut, params.TokenIn

	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	if s.isLocked {
		return nil, ErrPoolLocked
	}

	if s.isGraduated {
		return nil, ErrPoolGraduated
	}

	amountOut := &tokenAmountOut.Amount

	var (
		amountIn *uint256.Int
		gas      int64
		si       *SwapInfo
		err      error
	)

	isBuy := indexIn == 0
	if isBuy {
		amountIn, si, gas, err = s.buyExactOut(amountOut)
	} else {
		amountIn, si, gas, err = s.sellExactOut(amountOut)
	}
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: *amountIn},
		Gas:           gas,
		SwapInfo:      si,
	}, nil
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, _ valueobject.ChainID) bool {
	isBuy := s.GetTokenIndex(tokenIn) == 0
	return isBuy
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, _ string, _ valueobject.ChainID) bool {
	isBuy := s.GetTokenIndex(tokenIn) == 0
	return !isBuy
}

func (s *PoolSimulator) buy(amountIn *uint256.Int) (*uint256.Int, *SwapInfo, int64, error) {
	fee := getFeeAmount(amountIn, s.protocolFee)

	amountInAfterFee := amountIn.Sub(amountIn, fee) // fee is a fraction of amountIn

	amountOut, err := getAmountOut(amountInAfterFee, s.virtualNative, s.virtualToken, s.k)
	if err != nil {
		return nil, nil, 0, err
	}

	newRealTokenReserves, underflow := new(uint256.Int).SubOverflow(s.realTokenReserves, amountOut)
	// targetToken is the floor of the virtual token reserve: the curve sells nothing below it
	newVirtualToken := new(uint256.Int).Sub(s.virtualToken, amountOut) // amountOut < virtualToken, from getAmountOut
	if underflow || newVirtualToken.Lt(s.targetToken) {
		return nil, nil, 0, ErrTargetExceeded
	}

	newVirtualNative := new(uint256.Int).Add(s.virtualNative, amountInAfterFee)
	if err := checkInvariant(newVirtualNative, newVirtualToken, s.k); err != nil {
		return nil, nil, 0, err
	}

	return amountOut, &SwapInfo{
		Router:                s.router,
		NewVirtualNative:      newVirtualNative,
		NewVirtualToken:       newVirtualToken,
		NewRealNativeReserves: new(uint256.Int).Add(s.realNativeReserves, amountIn),
		NewRealTokenReserves:  newRealTokenReserves,
		IsBuy:                 true,
		IsLocked:              newVirtualToken.Eq(s.targetToken),
	}, buyGas, nil
}

func (s *PoolSimulator) sell(amountIn *uint256.Int) (*uint256.Int, *SwapInfo, int64, error) {
	amountOut, err := getAmountOut(amountIn, s.virtualToken, s.virtualNative, s.k)
	if err != nil {
		return nil, nil, 0, err
	}

	if amountOut.Gt(s.realNativeReserves) {
		return nil, nil, 0, ErrInsufficientLiquidity
	}

	newVirtualToken := new(uint256.Int).Add(s.virtualToken, amountIn)
	newVirtualNative := new(uint256.Int).Sub(s.virtualNative, amountOut) // amountOut < virtualNative, from getAmountOut
	if err := checkInvariant(newVirtualNative, newVirtualToken, s.k); err != nil {
		return nil, nil, 0, err
	}

	fee := getFeeAmount(amountOut, s.protocolFee)

	amountOutAfterFee := amountOut.Sub(amountOut, fee) // fee is a fraction of amountOut

	return amountOutAfterFee, &SwapInfo{
		Router:                s.router,
		NewVirtualNative:      newVirtualNative,
		NewVirtualToken:       newVirtualToken,
		NewRealNativeReserves: new(uint256.Int).Sub(s.realNativeReserves, amountOutAfterFee), // amountOut <= realNativeReserves, checked above
		NewRealTokenReserves:  new(uint256.Int).Add(s.realTokenReserves, amountIn),
		IsBuy:                 false,
	}, sellGas, nil
}

func (s *PoolSimulator) buyExactOut(amountOut *uint256.Int) (*uint256.Int, *SwapInfo, int64, error) {
	newRealTokenReserves, underflow := new(uint256.Int).SubOverflow(s.realTokenReserves, amountOut)
	var newVirtualNative, newVirtualToken uint256.Int
	_, belowZero := newVirtualToken.SubOverflow(s.virtualToken, amountOut)
	if underflow || belowZero || newVirtualToken.Lt(s.targetToken) {
		return nil, nil, 0, ErrTargetExceeded
	}

	amountInAfterFee, err := getAmountIn(amountOut, s.virtualNative, s.virtualToken, s.k)
	if err != nil {
		return nil, nil, 0, err
	}

	var diff uint256.Int
	diff.Sub(FeeDenom, s.protocolFee) // protocolFee <= FeeDenom on chain
	if diff.IsZero() {
		return nil, nil, 0, ErrInsufficientLiquidity
	}

	newVirtualNative.Add(s.virtualNative, amountInAfterFee)
	if err := checkInvariant(&newVirtualNative, &newVirtualToken, s.k); err != nil {
		return nil, nil, 0, err
	}

	var amountIn uint256.Int
	amountIn.Mul(amountInAfterFee, FeeDenom)
	amountIn.Add(&amountIn, &diff)
	amountIn.Sub(&amountIn, big256.U1) // sum is >= diff >= 1
	amountIn.Div(&amountIn, &diff)

	return &amountIn, &SwapInfo{
		NewVirtualNative:      &newVirtualNative,
		NewVirtualToken:       &newVirtualToken,
		NewRealNativeReserves: new(uint256.Int).Add(s.realNativeReserves, &amountIn),
		NewRealTokenReserves:  newRealTokenReserves,
		IsLocked:              newVirtualToken.Eq(s.targetToken),
	}, buyGas, nil
}

func (s *PoolSimulator) sellExactOut(amountOut *uint256.Int) (*uint256.Int, *SwapInfo, int64, error) {
	if amountOut.Gt(s.realNativeReserves) {
		return nil, nil, 0, ErrInsufficientLiquidity
	}

	var diff uint256.Int
	diff.Sub(FeeDenom, s.protocolFee) // protocolFee <= FeeDenom on chain
	if diff.IsZero() {
		return nil, nil, 0, ErrInsufficientLiquidity
	}

	var amountOutBeforeFee uint256.Int
	amountOutBeforeFee.Mul(amountOut, FeeDenom)
	amountOutBeforeFee.Add(&amountOutBeforeFee, &diff)
	amountOutBeforeFee.Sub(&amountOutBeforeFee, big256.U1) // sum is >= diff >= 1
	amountOutBeforeFee.Div(&amountOutBeforeFee, &diff)

	amountIn, err := getAmountIn(&amountOutBeforeFee, s.virtualToken, s.virtualNative, s.k)
	if err != nil {
		return nil, nil, 0, err
	}

	var newVirtualToken, newVirtualNative uint256.Int
	newVirtualToken.Add(s.virtualToken, amountIn)
	newVirtualNative.Sub(s.virtualNative, &amountOutBeforeFee) // amountOutBeforeFee < virtualNative, else getAmountIn fails the invariant
	if err := checkInvariant(&newVirtualNative, &newVirtualToken, s.k); err != nil {
		return nil, nil, 0, err
	}

	return amountIn, &SwapInfo{
		NewVirtualNative:      &newVirtualNative,
		NewVirtualToken:       &newVirtualToken,
		NewRealNativeReserves: new(uint256.Int).Sub(s.realNativeReserves, amountOut), // amountOut <= realNativeReserves, checked above
		NewRealTokenReserves:  new(uint256.Int).Add(s.realTokenReserves, amountIn),
	}, sellGas, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	if params.SwapInfo != nil {
		if si, ok := params.SwapInfo.(*SwapInfo); ok {
			s.virtualNative = si.NewVirtualNative
			s.virtualToken = si.NewVirtualToken
			s.realNativeReserves = si.NewRealNativeReserves
			s.realTokenReserves = si.NewRealTokenReserves
			if si.IsLocked {
				s.isLocked = true
			}
			return
		}
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.virtualNative = s.virtualNative.Clone()
	cloned.virtualToken = s.virtualToken.Clone()
	cloned.realNativeReserves = s.realNativeReserves.Clone()
	cloned.realTokenReserves = s.realTokenReserves.Clone()

	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return struct {
		BlockNumber uint64 `json:"blockNumber"`
	}{
		BlockNumber: s.Info.BlockNumber,
	}
}
