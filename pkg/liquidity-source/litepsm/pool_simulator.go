package litepsm

import (
	"slices"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	*Extra
	*StaticExtra
	DaiBal, GemBal       *uint256.Int
	TokenDecimalDiff     int8
	To18ConversionFactor *uint256.Int
}

var _ = pool.RegisterFactory0(DexTypeLitePSM, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	tokenDecimalDiff := int8(entityPool.Tokens[0].Decimals) - int8(entityPool.Tokens[1].Decimals)
	to18ConversionFactor := big256.TenPow(uint64(tokenDecimalDiff))

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:                  sim,
		Extra:                &extra,
		StaticExtra:          &staticExtra,
		DaiBal:               big256.New(entityPool.Reserves[0]),
		GemBal:               big256.New(entityPool.Reserves[1]),
		TokenDecimalDiff:     tokenDecimalDiff,
		To18ConversionFactor: to18ConversionFactor,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	amountIn := tokenAmountIn.Amount

	calcFunc, gas := p.sellGem, int64(gasSell)
	if p.IsGem(tokenOut) {
		calcFunc, gas = p.buyGem, gasBuy
	}
	daiAmt, _, err := calcFunc(&amountIn)
	if err != nil {
		return nil, err
	}
	if p.GemJoin != nil {
		gas += gasJoin
	}
	if p.Dai != nil {
		gas += gasWrap
	}
	if p.IsMint {
		gas += gasMint
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *daiAmt},
		Gas:            gas,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	cloned.DaiBal = new(uint256.Int).Set(p.DaiBal)
	cloned.GemBal = new(uint256.Int).Set(p.GemBal)
	if p.Vat != nil {
		// Extra is embedded by pointer: a new Extra, or the clone's vat would replace the original's.
		extra := *p.Extra
		extra.Vat = p.Vat.Clone()
		cloned.Extra = &extra
	}
	return &cloned
}

func (p *PoolSimulator) CloneBalance() pool.IPoolSim {
	cloned := *p
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	output := params.TokenAmountOut
	// copies: the helpers below reuse them as the new balances
	inputAmount := new(uint256.Int).Set(&params.TokenAmountIn.Amount)
	outputAmount := new(uint256.Int).Set(&output.Amount)

	if p.IsGem(output.Token) {
		p.updateBalanceBuyingGem(inputAmount, outputAmount)
		return
	}

	p.updateBalanceSellingGem(inputAmount, outputAmount)
}

func (p *PoolSimulator) GetMetaInfo(_, tokenOut string) any {
	isBuyGem := p.IsGem(tokenOut)
	var approvalAddress string
	if isBuyGem || p.GemJoin == nil || p.Dai != nil { // p.Dai != nil means PSM wrapper
		approvalAddress = p.GetAddress()
	} else {
		approvalAddress = hexutil.Encode(p.GemJoin[:])
	}
	return MetaInfo{
		IsBuyGem:         isBuyGem,
		TokenDecimalDiff: p.TokenDecimalDiff,
		PrecisionDecimal: Precision,
		ApprovalAddress:  approvalAddress,
		BlockNumber:      p.Info.BlockNumber,
	}
}

func (p *PoolSimulator) IsGem(token string) bool {
	return p.GetTokenIndex(token) == 1
}
