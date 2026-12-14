package uniswapv2

import (
	"bytes"
	"context"
	"math/big"
	"strings"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

var (
	// EIP-1167 runtime for the BSC FlapDirectTaxToken template.
	flapClone = common.FromHex("363d3d373d3d3d363d737777c57ff7dc441c1715b2e36fa581c48b7822225af43d82803e903d91602b57fd5bf3")
	flapABI   abi.ABI
)

func init() {
	var err error
	flapABI, err = abi.JSON(strings.NewReader(`[
		{"type":"function","name":"mainPool","inputs":[],"outputs":[{"type":"address"}]},
		{"type":"function","name":"transfer","inputs":[{"type":"address"},{"type":"uint256"}],"outputs":[{"type":"bool"}]},
		{"type":"function","name":"sellTaxRate","inputs":[],"outputs":[{"type":"uint256"}]},
		{"type":"function","name":"getReserves","inputs":[],"outputs":[{"name":"reserve0","type":"uint256"},{"name":"reserve1","type":"uint256"},{"name":"blockTimestampLast","type":"uint256"}]}
	]`))
	if err != nil {
		panic(err)
	}
}

// applyFlapSellTax probes the Pool Launch sell hook against the same block as the tracked reserves.
// A bump returns a copy of info; info itself is never changed.
func applyFlapSellTax(ctx context.Context, client *ethrpc.Client, block *big.Int, pair string,
	tokens [2]string, reserves [2]*big.Int, info *tokentax.TaxInfo,
) *tokentax.TaxInfo {
	if block == nil || block.Sign() <= 0 || info == nil || info.Token == "" {
		return info
	}
	pairAddress := common.HexToAddress(pair)
	for i, token := range tokens {
		if !strings.EqualFold(info.Token, token) || !strings.HasSuffix(token, "7777") || reserves[i] == nil || reserves[1-i] == nil ||
			reserves[i].Sign() <= 0 || reserves[1-i].Sign() <= 0 {
			continue
		}
		code, err := client.GetETHClient().CodeAt(ctx, common.HexToAddress(token), block)
		if err != nil || !bytes.Equal(code, flapClone) {
			continue
		}
		var mainPool common.Address
		var transferred bool
		var sellTax *big.Int
		var before, after struct {
			Reserve0, Reserve1, BlockTimestampLast *big.Int
		}
		// A zero transfer runs the sell hook without adding any user input.
		// The following reads see its effects within the same eth_call.
		req := client.NewRequest().SetContext(ctx).SetBlockNumber(block)
		req.AddCall(&ethrpc.Call{ABI: flapABI, Target: token, Method: "mainPool"}, []any{&mainPool})
		req.AddCall(&ethrpc.Call{ABI: flapABI, Target: pair, Method: "getReserves"}, []any{&before})
		req.AddCall(&ethrpc.Call{ABI: flapABI, Target: token, Method: "transfer",
			Params: []any{pairAddress, big.NewInt(0)}}, []any{&transferred})
		req.AddCall(&ethrpc.Call{ABI: flapABI, Target: token, Method: "sellTaxRate"}, []any{&sellTax})
		req.AddCall(&ethrpc.Call{ABI: flapABI, Target: pair, Method: "getReserves"}, []any{&after})
		if _, err := req.Aggregate(); err != nil || mainPool != pairAddress || !transferred ||
			sellTax == nil || sellTax.Sign() < 0 || !sellTax.IsUint64() || sellTax.Uint64() >= 10_000 ||
			before.Reserve0 == nil || before.Reserve1 == nil ||
			reserves[0].Cmp(before.Reserve0) != 0 || reserves[1].Cmp(before.Reserve1) != 0 {
			continue
		}

		post := [2]*big.Int{after.Reserve0, after.Reserve1}
		effective := flapEffectiveSellTax(sellTax.Uint64(), reserves[i], reserves[1-i], post[i], post[1-i])
		// effective is at least the token's sellTaxRate(). The sell is only ever raised to it: a higher
		// rate the probe found stands, and a lower one (a sell that reverted in the probe, or that it
		// could not run, read as 0) does not. The rate kept as the base is the probe's, which the next
		// refresh hands back to the schedule.
		if info.SellTaxBps == nil || info.SellTaxBps.CmpUint64(effective) < 0 {
			bumped := *info
			bumped.BaseSellTaxBps = new(uint256.Int)
			if info.SellTaxBps != nil {
				bumped.BaseSellTaxBps.Set(info.SellTaxBps)
			}
			bumped.SellTaxBps = uint256.NewInt(effective)
			return &bumped
		}
		return info
	}
	return info
}

func flapEffectiveSellTax(sellTax uint64, token, quote, postToken, postQuote *big.Int) uint64 {
	if postToken == nil || postQuote == nil || postToken.Sign() <= 0 || postQuote.Sign() <= 0 ||
		token.BitLen() > 112 || quote.BitLen() > 112 || postToken.BitLen() > 112 || postQuote.BitLen() > 112 {
		return sellTax
	}
	// Scale the retained input by the ratio of post-flush to pre-flush spot prices.
	// The reserve products and the basis-point multiplier use at most 238 bits.
	var numerator, denominator, scratch uint256.Int
	numerator.SetFromBig(token)
	scratch.SetFromBig(postQuote)
	numerator.Mul(&numerator, &scratch)
	numerator.Mul(&numerator, scratch.SetUint64(10_000-sellTax))
	denominator.SetFromBig(quote)
	scratch.SetFromBig(postToken)
	denominator.Mul(&denominator, &scratch)
	numerator.Div(&numerator, &denominator)
	if numerator.Lt(big256.UBasisPoint) {
		return max(sellTax, 10_000-max(uint64(1), numerator.Uint64()))
	}
	return sellTax
}
