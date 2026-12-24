package wombatstable

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func newPoolData(p poolDataResp) *poolData {
	var (
		poolTokens      = make([]*entity.PoolToken, len(p.Data.ListedTokens))
		poolReserves    = make([]string, len(p.Data.ListedTokens))
		lpTokenBalances = make(map[string]*uint256.Int)
	)

	for i, token := range p.Data.ListedTokens {
		t := hexutil.Encode(token[common.HashLength-common.AddressLength:])
		poolTokens[i] = &entity.PoolToken{
			Address:   t,
			Swappable: true,
		}
		poolReserves[i] = p.Data.Reserves[i].String()
		lpTokenBalances[t] = new(uint256.Int).Sub(big256.UMaxU128, p.Data.MintedLPTokens[i])
	}

	fee1e8 := new(uint256.Int).SetBytes(p.Data.PoolParams[:32])
	amp := new(uint256.Int).SetBytes(p.Data.PoolParams[32:])

	return &poolData{
		Tokens:          poolTokens,
		PoolReserves:    poolReserves,
		Amp:             amp,
		Fee1e18:         fee1e8,
		LpTokenBalances: lpTokenBalances,
	}
}
