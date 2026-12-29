package usd0pp

import (
	"time"

	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim

	paused    bool
	startTime int64
	endTime   int64

	gas Gas
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:       sim,
		paused:    extra.Paused,
		startTime: extra.StartTime,
		endTime:   extra.EndTime,
		gas:       defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	// NOTE: only allow to mint USD0PP from USD0, so tokenIn has to be USD0 and tokenOut has to be USD0++
	if params.TokenAmountIn.Token != s.Info.Tokens[0] && params.TokenOut != s.Info.Tokens[1] {
		return nil, ErrorInvalidTokenIn
	}

	// assume block.timestamp is current time
	blockTimestamp := time.Now().Unix()

	if err := s.mint(blockTimestamp); err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: params.TokenAmountIn.Amount},
		Gas:            s.gas.Mint,
	}, nil
}

// CloneState returns nil: cloning is unsupported.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) UpdateState(_ pool.UpdateStateParams) {

}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == USD0PP {
		return []string{USD0}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == USD0 {
		return []string{USD0PP}
	}
	return []string{}
}

// https://etherscan.io/address/0x52fef6a6ad48246a4c74824b9bf39ab26b77094d#code#F1#L184
func (s *PoolSimulator) mint(blockTimestamp int64) error {
	if blockTimestamp < s.startTime {
		return ErrBondNotStarted
	}
	if blockTimestamp >= s.endTime {
		return ErrBondEnded
	}
	return nil
}
