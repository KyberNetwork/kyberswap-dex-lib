package mkr_sky

import (
	"fmt"
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	fee  *uint256.Int
	rate *uint256.Int
	gas  int64
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, fmt.Errorf("failed to unmarshal static extra: %w", err)
	}

	numTokens := len(entityPool.Tokens)
	if numTokens != 2 {
		return nil, fmt.Errorf("invalid pool tokens %v, %v", entityPool, numTokens)
	}
	if numTokens != len(entityPool.Reserves) {
		return nil, fmt.Errorf("invalid pool reserves %v, %v", entityPool, numTokens)
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(entityPool.Address)
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:  sim,
		rate: staticExtra.Rate,
		fee:  uint256.NewInt(uint64(int64(entityPool.SwapFee * wad))),
		gas:  DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenInIndex := p.GetTokenIndex(param.TokenAmountIn.Token)
	tokenOutIndex := p.GetTokenIndex(param.TokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("invalid token indices: in=%d, out=%d", tokenInIndex, tokenOutIndex)
	}

	amountOut, err := p._MkrToSky(&param.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	if amountOut.IsZero() {
		return nil, fmt.Errorf("invalid output amount: %s", amountOut.Dec())
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  param.TokenOut,
			Amount: *amountOut,
		},
		Gas: p.gas,
	}, nil
}

// _MkrToSky converts MKR amount to SKY amount using the pool's rate and fee
func (p *PoolSimulator) _MkrToSky(mkrAmt *uint256.Int) (*uint256.Int, error) {
	var skyAmt, feeAmt uint256.Int
	if _, overflow := skyAmt.MulOverflow(mkrAmt, p.rate); overflow {
		return nil, number.ErrOverflow
	}

	if !p.fee.IsZero() {
		if _, overflow := feeAmt.MulDivOverflow(&skyAmt, p.fee, big256.BONE); overflow {
			return nil, number.ErrOverflow
		}
		if _, underflow := skyAmt.SubOverflow(&skyAmt, &feeAmt); underflow {
			return nil, number.ErrUnderflow
		}
	}

	return &skyAmt, nil
}

func (p *PoolSimulator) UpdateState(pool.UpdateStateParams) {}

func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) CanSwapTo(address string) []string {
	if strings.EqualFold(address, SkyAddress) {
		return []string{MkrAddress}
	}

	return []string{}
}

func (p *PoolSimulator) CanSwapFrom(address string) []string {
	if strings.EqualFold(address, MkrAddress) {
		return []string{SkyAddress}
	}

	return []string{}
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return struct {
		BlockNumber uint64 `json:"blockNumber"`
	}{
		BlockNumber: p.Info.BlockNumber,
	}
}
