package shared

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
)

type (
	Metadata struct {
		LastCreatedAtTimestamp *big.Int `json:"lastCreatedAtTimestamp"`
	}

	Token struct {
		Address  string `json:"id"`
		Name     string `json:"name"`
		Symbol   string `json:"symbol"`
		Decimals string `json:"decimals"`
	}

	SubgraphPool struct {
		ID                 string `json:"id"`
		BaseToken          Token  `json:"baseToken"`
		QuoteToken         Token  `json:"quoteToken"`
		BaseLpToken        Token  `json:"baseLpToken"`
		I                  string `json:"i"`
		K                  string `json:"k"`
		LpFeeRate          string `json:"lpFeeRate"`
		MtFeeRate          string `json:"mtFeeRate"`
		BaseReserve        string `json:"baseReserve"`
		QuoteReserve       string `json:"quoteReserve"`
		IsTradeAllowed     bool   `json:"isTradeAllowed"`
		Type               string `json:"type"`
		CreatedAtTimestamp string `json:"createdAtTimestamp"`
	}

	StaticExtra struct {
		PoolId           string `json:"poolId,omitempty"`
		LpToken          string `json:"lpToken,omitempty"`
		Type             string `json:"type"`
		DodoV1SellHelper string `json:"dodoV1SellHelper,omitempty"`
	}
)

// V1 pool
type (
	V1TargetReserve struct {
		BaseTarget  *big.Int `json:"baseTarget"`
		QuoteTarget *big.Int `json:"quoteTarget"`
	}

	V1Extra struct {
		B              *uint256.Int `json:"B"`
		Q              *uint256.Int `json:"Q"`
		B0             *uint256.Int `json:"B0"`
		Q0             *uint256.Int `json:"Q0"`
		RStatus        int          `json:"rStatus"`
		OraclePrice    *uint256.Int `json:"oraclePrice"`
		K              *uint256.Int `json:"k"`
		MtFeeRate      *uint256.Int `json:"mtFeeRate"`
		LpFeeRate      *uint256.Int `json:"lpFeeRate"`
		TradeAllowed   bool         `json:"tradeAllowed"`
		SellingAllowed bool         `json:"sellingAllowed"`
		BuyingAllowed  bool         `json:"buyingAllowed"`
		Swappable      bool         `json:"swappable"`
	}
)

// V2 pool
type (
	V2PMMState struct {
		I  *big.Int `json:"i"`
		K  *big.Int `json:"K"`
		B  *big.Int `json:"B"`
		Q  *big.Int `json:"Q"`
		B0 *big.Int `json:"B0"`
		Q0 *big.Int `json:"Q0"`
		R  *big.Int `json:"R"`
	}

	V2FeeRate struct {
		MtFeeRate *big.Int `json:"mtFeeRate"`
		LpFeeRate *big.Int `json:"lpFeeRate"`
	}

	V2Extra struct {
		I                  *uint256.Int `json:"i"`
		K                  *uint256.Int `json:"K"`
		B                  *uint256.Int `json:"B"`
		Q                  *uint256.Int `json:"Q"`
		B0                 *uint256.Int `json:"B0"`
		Q0                 *uint256.Int `json:"Q0"`
		R                  *uint256.Int `json:"R"`
		MtFeeRate          *uint256.Int `json:"mtFeeRate"`
		LpFeeRate          *uint256.Int `json:"lpFeeRate"`
		MinBaseSwapAmount  *uint256.Int `json:"mB,omitempty"`
		MinQuoteSwapAmount *uint256.Int `json:"mQ,omitempty"`
		BaseBalance        *uint256.Int `json:"bB,omitempty"`
		QuoteBalance       *uint256.Int `json:"qB,omitempty"`
	}

	V2Meta struct {
		Type        string `json:"type"`
		BaseToken   string `json:"baseToken"`
		QuoteToken  string `json:"quoteToken"`
		BlockNumber uint64 `json:"blockNumber"`
	}

	V2Gas struct {
		SellBase  int64
		SellQuote int64
	}

	// V2SwapInfo is what a DODO V2 sellBase/sellQuote quote leaves for UpdateBalance besides the amounts.
	V2SwapInfo struct {
		// PayAmount is the amount the contract swaps: balance - reserve, i.e. the user's amount plus the
		// unsynced surplus of the token sold.
		PayAmount *uint256.Int `json:"payAmount"`
		// MtFee leaves the pool with the receive amount; the lp fee stays in the pool.
		MtFee *uint256.Int `json:"mtFee"`
		// NewR is the R state after the swap. DPP and DSP store it, and the target of the token sold
		// (NewTarget, the adjusted target before the swap), only when it differs from R.
		NewR      libv2.RState `json:"newR"`
		NewTarget *uint256.Int `json:"newTarget"`
	}
)

// BaseSurplus is the unsynced base balance that sellBase swaps together with the user's amount
// (the contract takes balance - reserve as the input).
func (e V2Extra) BaseSurplus() *uint256.Int { return surplus(e.BaseBalance, e.B) }

// QuoteSurplus is the unsynced quote balance that sellQuote swaps together with the user's amount.
func (e V2Extra) QuoteSurplus() *uint256.Int { return surplus(e.QuoteBalance, e.Q) }

func surplus(balance, reserve *uint256.Int) *uint256.Int {
	if balance == nil || reserve == nil || balance.Cmp(reserve) <= 0 {
		return new(uint256.Int)
	}
	return new(uint256.Int).Sub(balance, reserve)
}
