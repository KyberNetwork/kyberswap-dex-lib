package dexT1

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// Crash regression: on debt-OFF pools the disabled debt side must never reach the
// ratio/utilization math. The reviewer saw a division-by-zero panic in ratiosUtil on the second
// same-direction swap (eth 0xb96cee75, plasma 0x36a905dc). These snapshots are tracked at the fork
// blocks used by the on-chain harness (_brief/r10); outputs are pinned to the wei-exact values the
// harness verified against the chain with the block timestamp pinned to the tracked snapshot.

const ethDebtOffFixture = `{"address":"0xb96cee75211700bc148b95b1c907d726791f4457","swapFee":0.02,"exchange":"fluid-dex-t1","timestamp":1796817586,"reserves":["7268937188763187682000000","8585450620206"],"tokens":[{"address":"0x5086bf358635b81d8c47c66d1c8b9e567db70c72","decimals":18,"swappable":true},{"address":"0xdac17f958d2ee523a2206206994597c13d831ec7","decimals":6,"swappable":true}],"extra":"{\"CollateralReserves\":{\"token0RealReserves\":7268937188763187682,\"token1RealReserves\":17170901240412000000,\"token0ImaginaryReserves\":8218884524411963155373,\"token1ImaginaryReserves\":9192049757899541207907},\"DebtReserves\":{\"token0Debt\":0,\"token1Debt\":0,\"token0RealReserves\":0,\"token1RealReserves\":0,\"token0ImaginaryReserves\":0,\"token1ImaginaryReserves\":0},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":7268937188763187682476032,\"expandsTo\":7268937188763187682476032,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":8585450620206,\"expandsTo\":8585450620206,\"expandDuration\":0},\"borrowableToken0\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0},\"borrowableToken1\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0}},\"CenterPrice\":1118706325177138400000000000,\"chainState\":{\"rawSupply0\":7268937188763187682476032,\"rawSupply1\":14773942026274,\"rawBorrow0\":0,\"rawBorrow1\":0,\"supply0Interest\":true,\"supply1Interest\":true,\"borrow0Interest\":false,\"borrow1Interest\":false,\"supplyExPrice0\":1000000000000,\"supplyExPrice1\":1162242359546,\"borrowExPrice0\":1000000000000,\"borrowExPrice1\":1230231480785,\"geometricMean\":1117304963828885427351701596,\"upperRange\":1120386905535441562343515272,\"lowerRange\":1114231499876429846400000000,\"fee\":200,\"revenueCut\":99995000,\"colEnabled\":true,\"debtEnabled\":false,\"timestamp\":1796798199,\"userSupplyWord0\":399563538111794400973640093137103227152533818084599876013031467063,\"userSupplyWord1\":22661282176421434290923570854605075732203934426126186882261988384162774533121,\"userBorrowWord0\":0,\"userBorrowWord1\":0,\"configWord0\":45671926166590716196341031100955122796855681748063939461120,\"configWord1\":56186462827965875599994536031686484651184201045500334965279,\"totalAmountsWord0\":15871829757707675421,\"totalAmountsWord1\":6882589021080862043686073054524450876429419618046006272,\"configs2Word0\":0,\"configs2Word1\":0,\"maxUtilDex0\":10000,\"maxUtilDex1\":10000,\"liquidityBalance0\":33299228859513395479759007,\"liquidityBalance1\":29224869608158}}","staticExtra":"{\"dexReservesResolver\":\"0x05Bd8269A20C472b148246De20E6852091BF16Ff\",\"hasNative\":false}","blockNumber":26590888}`

const plasmaDebtOffFixture = `{"address":"0x36a905dcd12c0201f884fafda71e63e9547975da","swapFee":0.02,"exchange":"fluid-dex-t1","timestamp":1796817937,"reserves":["123246451191780552000000","380012359631"],"tokens":[{"address":"0x0b2b2b2076d95dda7817e785989fe353fe955ef9","decimals":18,"swappable":true},{"address":"0xb8ce59fc3717ada4c02eadf9682a9e934f625ebb","decimals":6,"swappable":true}],"extra":"{\"CollateralReserves\":{\"token0RealReserves\":123246451191780552,\"token1RealReserves\":380012359631000000,\"token0ImaginaryReserves\":166833547661881841666,\"token1ImaginaryReserves\":188729250813219535713},\"DebtReserves\":{\"token0Debt\":0,\"token1Debt\":0,\"token0RealReserves\":0,\"token1RealReserves\":0,\"token0ImaginaryReserves\":0,\"token1ImaginaryReserves\":0},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":123246451191780552474624,\"expandsTo\":123246451191780552474624,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":380012359631,\"expandsTo\":380012359631,\"expandDuration\":0},\"borrowableToken0\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0},\"borrowableToken1\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0}},\"CenterPrice\":1131216673559763591000000000,\"chainState\":{\"rawSupply0\":123246451191780552474624,\"rawSupply1\":360330849720,\"rawBorrow0\":0,\"rawBorrow1\":0,\"supply0Interest\":true,\"supply1Interest\":true,\"borrow0Interest\":false,\"borrow1Interest\":false,\"supplyExPrice0\":1000000000000,\"supplyExPrice1\":1054620663002,\"borrowExPrice0\":1000000000000,\"borrowExPrice1\":1073479129731,\"geometricMean\":1129799640968502482097097393,\"upperRange\":1132916047631210406609914872,\"lowerRange\":1126691806865524536636000000,\"fee\":200,\"revenueCut\":99995000,\"colEnabled\":true,\"debtEnabled\":false,\"timestamp\":1796816414,\"userSupplyWord0\":290963451204683320171966240206133106343080046321887199023330747947,\"userSupplyWord1\":323809264829337081404043945373586469938633875484718203443292631041,\"userBorrowWord0\":0,\"userBorrowWord1\":0,\"configWord0\":45671926166590716196341031100955122805947044272641231290368,\"configWord1\":49026827281365841538125069787974815395159120175943601619434,\"totalAmountsWord0\":12035944805714922012,\"totalAmountsWord1\":642618664653065069745536355780670492227481702735194368,\"configs2Word0\":0,\"configs2Word1\":0,\"maxUtilDex0\":10000,\"maxUtilDex1\":10000,\"liquidityBalance0\":12620608475195074384764073,\"liquidityBalance1\":4617469561373}}","staticExtra":"{\"dexReservesResolver\":\"0x05Bd8269A20C472b148246De20E6852091BF16Ff\",\"hasNative\":false}","blockNumber":39840726}`

func TestDebtOffReuse_NoPanicPinnedOutputs(t *testing.T) {
	t.Parallel()
	amts := []*big.Int{big.NewInt(1e18), big.NewInt(1e18), big.NewInt(1e6)}
	for _, tc := range []struct {
		fixture string
		want    [3]string
	}{
		{ethDebtOffFixture, [3]string{"1118182", "1118182", "893950856124000000"}},
		{plasmaDebtOffFixture, [3]string{"1131016", "1131016", "883806740867000000"}},
	} {
		var ep entity.Pool
		require.NoError(t, json.Unmarshal([]byte(tc.fixture), &ep))
		sim, err := NewPoolSimulator(ep)
		require.NoError(t, err)
		require.False(t, sim.ChainState.DebtEnabled)
		// same direction twice, then reverse — the sequence that crashed pre-round-7 code
		for i, dir := range []bool{true, true, false} {
			in, out := ep.Tokens[0].Address, ep.Tokens[1].Address
			if !dir {
				in, out = out, in
			}
			res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: in, Amount: amts[i]},
				TokenOut:      out,
			})
			require.NoError(t, err, "step %d", i)
			require.Equal(t, tc.want[i], res.TokenAmountOut.Amount.String(), "step %d", i)
			sim.UpdateBalance(pool.UpdateBalanceParams{
				TokenAmountIn:  pool.TokenAmount{Token: in, Amount: amts[i]},
				TokenAmountOut: pool.TokenAmount{Token: out, Amount: res.TokenAmountOut.Amount},
				SwapInfo:       res.SwapInfo,
			})
		}
		// a further quote on the evolved state must return a result or an error, never panic
		require.NotPanics(t, func() {
			_, _ = sim.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: ep.Tokens[0].Address, Amount: big.NewInt(1e15)},
				TokenOut:      ep.Tokens[1].Address,
			})
		})
	}
}
