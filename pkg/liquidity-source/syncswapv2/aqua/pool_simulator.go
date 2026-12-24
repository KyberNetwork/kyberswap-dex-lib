package syncswapv2aqua

import (
	"fmt"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/syncswap"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	AMultiplier = uint256.NewInt(10000)
	Precision   = big256.BONE
)

type PoolSimulator struct {
	pool.Sim
	vaultAddress     string
	swapFeesMin      []*uint256.Int
	swapFeesMax      []*uint256.Int
	swapFeesGamma    []*uint256.Int
	Precisions       []*uint256.Int
	A                *uint256.Int
	Gamma            *uint256.Int
	gas              syncswap.Gas
	PriceScalePacked *uint256.Int
	D                *uint256.Int
	LastPricesPacked *uint256.Int
	FutureTime       int64

	PriceOraclePacked   *uint256.Int
	LastPricesTimestamp int64
	LpSupply            *uint256.Int
	XcpProfit           *uint256.Int
	VirtualPrice        *uint256.Int
	NotAdjusted         bool
	AllowedExtraProfit  *uint256.Int
	AdjustmentStep      *uint256.Int
	MaHalfTime          *uint256.Int

	InitialTime  int64
	InitialA     int64
	FutureA      int64
	InitialGamma int64
	FutureGamma  int64
}

var _ = pool.RegisterFactory0(PoolTypeSyncSwapV2Aqua, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra ExtraAquaPool
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:                 sim,
		vaultAddress:        extra.VaultAddress,
		swapFeesMin:         []*uint256.Int{extra.SwapFee0To1Min, extra.SwapFee1To0Min},
		swapFeesMax:         []*uint256.Int{extra.SwapFee0To1Max, extra.SwapFee1To0Max},
		swapFeesGamma:       []*uint256.Int{extra.SwapFee0To1Gamma, extra.SwapFee1To0Gamma},
		PriceScalePacked:    extra.PriceScale,
		D:                   extra.D,
		A:                   extra.A,
		Gamma:               extra.Gamma,
		Precisions:          []*uint256.Int{extra.Token0PrecisionMultiplier, extra.Token1PrecisionMultiplier},
		LastPricesPacked:    extra.LastPrices,
		FutureTime:          extra.FutureTime,
		PriceOraclePacked:   extra.PriceOracle,
		LastPricesTimestamp: extra.LastPricesTimestamp,
		LpSupply:            extra.LpSupply,
		XcpProfit:           extra.XcpProfit,
		VirtualPrice:        extra.VirtualPrice,
		NotAdjusted:         false,
		AllowedExtraProfit:  extra.AllowedExtraProfit,
		AdjustmentStep:      extra.AdjustmentStep,
		MaHalfTime:          extra.MaHalfTime,

		InitialTime:  extra.InitialTime,
		InitialA:     extra.InitialA,
		FutureA:      extra.FutureA,
		InitialGamma: extra.InitialGamma,
		FutureGamma:  extra.FutureGamma,
	}, nil
}

func (t *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	// swap from token to token
	var tokenIndexFrom = t.GetTokenIndex(tokenAmountIn.Token)
	var tokenIndexTo = t.GetTokenIndex(tokenOut)
	amountOut, _, err := t.GetDy(
		tokenIndexFrom,
		tokenIndexTo,
		&tokenAmountIn.Amount,
	)
	if err != nil {
		return nil, err
	}
	if !amountOut.IsZero() {
		return &pool.CalcAmtOutResult{
			TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
			Gas:            t.gas.Swap,
		}, nil
	}
	return nil, fmt.Errorf(
		"tokenIndexFrom %v or tokenIndexTo %v is not correct", tokenIndexFrom, tokenIndexTo,
	)
}

func (t *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	_, _ = t.Exchange(t.GetTokenIndex(input.Token), t.GetTokenIndex(output.Token), &input.Amount)
}

// CloneState is not supported.
func (t *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return syncswap.Meta{
		VaultAddress: addressZero,
		BlockNumber:  p.Info.BlockNumber,
	}
}
