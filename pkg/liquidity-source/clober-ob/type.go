package cloberob

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	cloberlib "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/clober-ob/libraries"
)

type Liquidity struct {
	Tick  cloberlib.Tick `json:"tick"`
	Depth uint64         `json:"depth"`
}

type Extra struct {
	Depths []Liquidity `json:"depths"`
}

type StaticExtra struct {
	Base        common.Address      `json:"b"`
	Quote       common.Address      `json:"q"`
	UnitSize    uint64              `json:"unitSize"`
	MakerPolicy cloberlib.FeePolicy `json:"makerPolicy"`
	TakerPolicy cloberlib.FeePolicy `json:"takerPolicy"`
	Hooks       common.Address      `json:"hooks"`
	BookManager common.Address      `json:"bookManager"`
}

type Meta struct {
	BookManager common.Address      `json:"bookManager"`
	Base        common.Address      `json:"b"`
	Quote       common.Address      `json:"q"`
	UnitSize    uint64              `json:"unitSize"`
	MakerPolicy cloberlib.FeePolicy `json:"makerPolicy"`
	TakerPolicy cloberlib.FeePolicy `json:"takerPolicy"`
	Hooks       common.Address      `json:"hooks"`
	HookData    []byte              `json:"hookData"`

	BlockNumber uint64 `json:"blockNumber"`
}

type SwapInfo struct {
	SpentBaseAmount *uint256.Int `json:"spentBaseAmount"`
	LimitPrice      *uint256.Int `json:"limitPrice"`
}

type GetExpectedOutputParams struct {
	Id             *uint256.Int
	LimitPrice     *uint256.Int
	BaseAmount     *uint256.Int
	MinQuoteAmount *uint256.Int
	HookData       []byte
}

type SubgraphBook struct {
	Id                string `json:"id"`
	UnitSize          string `json:"unitSize"`
	MakerPolicy       string `json:"makerPolicy"`
	MakerFee          string `json:"makerFee"`
	IsMakerFeeInQuote bool   `json:"isMakerFeeInQuote"`
	TakerPolicy       string `json:"takerPolicy"`
	TakerFee          string `json:"takerFee"`
	IsTakerFeeInQuote bool   `json:"isTakerFeeInQuote"`
	Base              struct {
		Id       string `json:"id"`
		Name     string `json:"name"`
		Symbol   string `json:"symbol"`
		Decimals string `json:"decimals"`
	} `json:"base"`
	Quote struct {
		Id       string `json:"id"`
		Name     string `json:"name"`
		Symbol   string `json:"symbol"`
		Decimals string `json:"decimals"`
	} `json:"quote"`
	Hooks              string `json:"hooks"`
	Tick               string `json:"tick"`
	CreatedAtTimestamp string `json:"createdAtTimestamp"`
}

type SubgraphLiquidity struct {
	Tick       string `json:"tick"`
	UnitAmount string `json:"unitAmount"`
	Price      string `json:"price"`
}

// events. Read fields outside the topics are pointers: a log with no data leaves them nil, as abigen did.

type openEvent struct {
	Id                       uint256.Int
	Base, Quote              common.Address
	UnitSize                 uint64
	MakerPolicy, TakerPolicy *uint32
	Hooks                    common.Address
}

type makeEvent struct {
	BookId     uint256.Int
	User       common.Address
	Tick       *int32
	OrderIndex uint256.Int
	Unit       uint64
	Provider   common.Address
}

type takeEvent struct {
	BookId uint256.Int
	User   common.Address
	Tick   *int32
	Unit   uint64
}

// orderEvent is Claim or Cancel.
type orderEvent struct {
	OrderId uint256.Int
	Unit    uint64
}
