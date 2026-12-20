package syncswapv2classic

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/syncswap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type PoolSimulator struct {
	pool.Pool
	vaultAddress string
	swapFees     []*uint256.Int
	gas          syncswap.Gas
}

var _ = pool.RegisterFactory0(PoolTypeSyncSwapV2Classic, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra ExtraClassicPool
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var tokens = make([]string, 2)
	tokens[0] = entityPool.Tokens[0].Address
	tokens[1] = entityPool.Tokens[1].Address

	var reserves = make([]*big.Int, 2)
	reserves[0] = bignumber.NewBig10(entityPool.Reserves[0])
	reserves[1] = bignumber.NewBig10(entityPool.Reserves[1])

	var vaultAddress = extra.VaultAddress

	var swapFees = make([]*uint256.Int, 2)
	swapFees[0] = extra.SwapFee0To1
	swapFees[1] = extra.SwapFee1To0

	var info = pool.PoolInfo{
		Address:     strings.ToLower(entityPool.Address),
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      tokens,
		Reserves:    reserves,
		BlockNumber: entityPool.BlockNumber,
	}

	return &PoolSimulator{
		Info:         info,
		vaultAddress: vaultAddress,
		swapFees:     swapFees,
		gas:          DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	var tokenInIndex = p.GetTokenIndex(tokenAmountIn.Token)
	var tokenOutIndex = p.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return &pool.CalcAmountOutResult{}, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountOut := getAmountOut(
		uint256.MustFromBig(tokenAmountIn.Amount),
		uint256.MustFromBig(p.Info.Reserves[tokenInIndex]),
		uint256.MustFromBig(p.Info.Reserves[tokenOutIndex]),
		p.swapFees[tokenInIndex],
	)

	if amountOut.Cmp(uint256.NewInt(0)) <= 0 {
		return &pool.CalcAmountOutResult{}, fmt.Errorf("amountOut is %d", amountOut.Uint64())
	}

	if amountOut.Cmp(uint256.MustFromBig(p.Info.Reserves[tokenOutIndex])) > 0 {
		return &pool.CalcAmountOutResult{}, fmt.Errorf("amountOut is %d bigger then reserve %d", amountOut.Uint64(), p.Info.Reserves[tokenOutIndex])
	}

	tokenAmountOut := &pool.TokenAmount{
		Token:  tokenOut,
		Amount: amountOut.ToBig(),
	}

	fee := &pool.TokenAmount{
		Token:  tokenAmountOut.Token,
		Amount: nil,
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: tokenAmountOut,
		Fee:            fee,
		Gas:            p.gas.Swap,
	}, nil
}

func (p *PoolSimulator) CalcAmountIn(param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenAmountOut := param.TokenAmountOut
	tokenIn := param.TokenIn
	var tokenInIndex = p.GetTokenIndex(tokenIn)
	var tokenOutIndex = p.GetTokenIndex(tokenAmountOut.Token)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return &pool.CalcAmountInResult{}, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	if tokenAmountOut.Amount.Cmp(p.Info.Reserves[tokenOutIndex]) > 0 {
		return &pool.CalcAmountInResult{}, fmt.Errorf("expected amountOut is %v bigger than reserve %v", tokenAmountOut.Amount.String(), p.Info.Reserves[tokenOutIndex])
	}

	amountIn := _getAmountIn(
		p.swapFees[tokenInIndex],
		uint256.MustFromBig(tokenAmountOut.Amount),
		uint256.MustFromBig(p.Info.Reserves[tokenInIndex]),
		uint256.MustFromBig(p.Info.Reserves[tokenOutIndex]),
	)

	if amountIn.Cmp(uint256.NewInt(0)) <= 0 {
		return &pool.CalcAmountInResult{}, fmt.Errorf("amountOut is %v", amountIn.String())
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: amountIn.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: nil,
		},
		Gas: p.gas.Swap,
	}, nil
}

// CloneState is a copy of p that UpdateBalance can change without changing p: UpdateBalance only puts new
// reserves into Info.Reserves, so the copy gets a slice of its own, and the rest is never changed after it is made.
func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	var input, output = params.TokenAmountIn, params.TokenAmountOut
	var tokenInIndex = p.GetTokenIndex(input.Token)
	var tokenOutIndex = p.GetTokenIndex(output.Token)

	// On-chain reserves track full vault/ERC20 balances: the whole input stays
	// in reserves, the fee only reduces the quoted output via amountInWithFee.
	// See SyncSwapClassicPool.swap -> _updateReserves(balances).
	var inputAmount = input.Amount
	var outputAmount = output.Amount

	p.Info.Reserves[tokenInIndex] = new(big.Int).Add(p.Info.Reserves[tokenInIndex], inputAmount)
	p.Info.Reserves[tokenOutIndex] = new(big.Int).Sub(p.Info.Reserves[tokenOutIndex], outputAmount)
}

func (p *PoolSimulator) CalcExactQuote(tokenIn string, tokenOut string, base *big.Int) *big.Int {
	var tokenInIndex = p.GetTokenIndex(tokenIn)
	var tokenOutIndex = p.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return bignumber.ZeroBI
	}

	exactQuote := getAmountOut(
		uint256.MustFromBig(base),
		uint256.MustFromBig(p.Info.Reserves[tokenInIndex]),
		uint256.MustFromBig(p.Info.Reserves[tokenOutIndex]),
		p.swapFees[tokenInIndex],
	)

	return exactQuote.ToBig()
}

func (p *PoolSimulator) CanSwapTo(address string) []string {
	var ret = make([]string, 0)
	var tokenInIndex = p.GetTokenIndex(address)
	if tokenInIndex < 0 {
		return ret
	}
	for i := 0; i < len(p.Info.Tokens); i++ {
		if i != tokenInIndex {
			ret = append(ret, p.Info.Tokens[i])
		}
	}

	return ret
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return syncswap.Meta{
		VaultAddress: addressZero,
		BlockNumber:  p.Info.BlockNumber,
	}
}

func (p *PoolSimulator) GetMidPrice(tokenIn string, tokenOut string, base *big.Int) *big.Int {
	return bignumber.ZeroBI
}

func (p *PoolSimulator) GetLpToken() string {
	return p.GetAddress()
}
