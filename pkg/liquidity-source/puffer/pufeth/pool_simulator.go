package pufeth

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// Depositor: https://etherscan.io/address/0x4aa799c5dfc01ee7d790e3bf1a7c2257ce1dceff
// Vault: https://etherscan.io/address/0xD9A442856C234a39a81a089C06451EBAa4306a72
type PoolSimulator struct {
	pool.Sim

	// totalSupply: PufferVaultMethodTotalSupply
	totalSupply *uint256.Int

	// totalAssets: PufferVaultMethodTotalAssets
	totalAssets *uint256.Int

	// totalPooledEther: LidoMethodGetTotalPooledEther
	totalPooledEther *uint256.Int

	// totalShares: LidoMethodGetTotalShares
	totalShares *uint256.Int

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
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:              sim,
		totalSupply:      extra.TotalSupply,
		totalAssets:      extra.TotalAssets,
		totalPooledEther: extra.TotalPooledEther,
		totalShares:      extra.TotalShares,
		gas:              defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	// NOTE: only support tokenIn = stETH, wstETH and tokenOut is pufETH
	if params.TokenAmountIn.Token != s.Info.Tokens[1] && params.TokenAmountIn.Token != s.Info.Tokens[2] || params.TokenOut != s.Info.Tokens[0] {
		return nil, ErrUnsupportedSwap
	}

	amountIn := new(uint256.Int).Set(&params.TokenAmountIn.Amount)

	gas := s.gas.depositStETH
	if params.TokenAmountIn.Token == s.Info.Tokens[2] {
		amountIn = s.unwrap(amountIn)
		gas = s.gas.depositWstETH
	}

	amountOut, err := s.convertToShares(amountIn)
	if err != nil {
		return nil, err
	}

	isStETH := params.TokenAmountIn.Token == s.Info.Tokens[1]

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: *amountOut},
		Gas:            gas,
		SwapInfo: SwapExtra{
			IsStETH: isStETH,
		},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	amountIn, amountOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount

	s.totalSupply = new(uint256.Int).Add(s.totalSupply, amountOut)

	if params.TokenAmountIn.Token == s.Info.Tokens[2] {
		s.totalAssets = new(uint256.Int).Add(s.totalAssets, s.unwrap(amountIn))
	} else {
		s.totalAssets = new(uint256.Int).Add(s.totalAssets, amountIn)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

// NOTE: only support tokenIn = stETH, wstETH and tokenOut is pufETH
func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == PUFETH {
		return []string{STETH, WSTETH}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == STETH || token == WSTETH {
		return []string{PUFETH}
	}
	return []string{}
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) unwrap(amount *uint256.Int) *uint256.Int {
	return new(uint256.Int).Div(
		new(uint256.Int).Mul(amount, s.totalPooledEther),
		s.totalShares,
	)
}

func (s *PoolSimulator) convertToShares(amount *uint256.Int) (*uint256.Int, error) {
	return Math.MulDivF(amount, new(uint256.Int).Add(s.totalSupply, number.Number_1), new(uint256.Int).Add(s.totalAssets, number.Number_1))
}
