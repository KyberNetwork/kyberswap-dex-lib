package dexT1

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// bsc entity.Pool fixtures captured at block 138332644 (workr6/enum_bsc.json): the Liquidity
// userModule there is the pre-2026 variant (config bits 44-57 = storage-update threshold 10).

const bscFixture0 = `{"address":"0x0b1a513ee24972daef112bc777a5610d4325c9e7","swapFee":0.9,"exchange":"fluid-dex-t1","type":"fluid-dex-t1","timestamp":1796816621,"reserves":["2798999934919625000000","267350289230589000000"],"tokens":[{"address":"0x55d398326f99059ff775485246999027b3197955","decimals":18,"swappable":true},{"address":"0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d","decimals":18,"swappable":true}],"extra":"{\"CollateralReserves\":{\"token0RealReserves\":0,\"token1RealReserves\":0,\"token0ImaginaryReserves\":0,\"token1ImaginaryReserves\":0},\"DebtReserves\":{\"token0Debt\":267716856051108,\"token1Debt\":2799366500897135,\"token0RealReserves\":2798999934919625,\"token1RealReserves\":267350289230589,\"token0ImaginaryReserves\":2044210143831241519,\"token1ImaginaryReserves\":2041678493624388834},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":0,\"expandsTo\":0,\"expandDuration\":0},\"borrowableToken0\":{\"available\":182290100915819521116896,\"expandsTo\":182290100915819521116896,\"expandDuration\":0},\"borrowableToken1\":{\"available\":122160125798106930527701,\"expandsTo\":122160125798106930527701,\"expandDuration\":0}},\"CenterPrice\":999999999725139423651692544,\"chainState\":{\"rawSupply0\":0,\"rawSupply1\":0,\"rawBorrow0\":259227845790045466624,\"rawBorrow1\":2693420314013209722880,\"supply0Interest\":false,\"supply1Interest\":false,\"borrow0Interest\":true,\"borrow1Interest\":true,\"supplyExPrice0\":1022592316218,\"supplyExPrice1\":1028650712770,\"borrowExPrice0\":1032747293159,\"borrowExPrice1\":1039335185204,\"geometricMean\":999999999725139423651692543,\"upperRange\":1001502253104796618579561886,\"lowerRange\":998499999725551714516215005,\"fee\":9000,\"revenueCut\":99100000,\"colEnabled\":false,\"debtEnabled\":true,\"timestamp\":1796816621,\"userSupplyWord0\":0,\"userSupplyWord1\":0,\"userBorrowWord0\":57896108705223288834733750604127574812137568240261070153994213114803982749209,\"userBorrowWord1\":57896108381702694700508082163591777541013088301742922657787401311552200302625,\"configWord0\":47165768672316016451110495314846823522055221837578027663579,\"configWord1\":47466669709289009384151743286948806949311230580217096962214,\"totalAmountsWord0\":4570525386855259423352348075841292875232065240837817245975,\"totalAmountsWord1\":3554556040386031576260447757666836035205016444816166458134,\"configs2Word0\":0,\"configs2Word1\":0,\"maxUtilDex0\":10000,\"maxUtilDex1\":10000,\"liquidityBalance0\":184792089701477146935280,\"liquidityBalance1\":122693199273827344174768}}","staticExtra":"{\"dexReservesResolver\":\"0x05Bd8269A20C472b148246De20E6852091BF16Ff\",\"hasNative\":false,\"constants\":{\"liquidity\":\"0x52aa899454998be5b000ad077a46bbe360f4e497\",\"token0\":\"0x55d398326f99059ff775485246999027b3197955\",\"token1\":\"0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d\",\"supplyToken0Slot\":\"0x5af7f6e3ddb50382ca10e8a412c8573a209b7fce2fa3285a8c5dd0988c1f1df3\",\"borrowToken0Slot\":\"0x3c36095d783b4725b776a489645af9ac8097b7f51ca72522a531381b499dcd66\",\"supplyToken1Slot\":\"0xfbe8029ea48b278615b7ed41eb18bf260a4b9f353dc5f49da66fd4e0f116ca8c\",\"borrowToken1Slot\":\"0x58f7904c96a9b8c41a7721e2c67c58422e839a981562e13235b5ff14889daea6\",\"exchangePriceToken0Slot\":\"0xbe7e8b593c587757df43fe627f038bd050d64d2c83ba30ccdf91e18e298f9082\",\"exchangePriceToken1Slot\":\"0x548d00b1bdda0f82fe93bffb934f558d966293951687c12b422f90d7aa6a5b1c\"}}","blockNumber":138332645}`

const bscFixture1 = `{"address":"0xde632c3a214d5f14c1d8ddf0b92f8bcd188fee45","swapFee":0.005,"exchange":"fluid-dex-t1","type":"fluid-dex-t1","timestamp":1796816624,"reserves":["6364399872581941000000","4409768701182764000000"],"tokens":[{"address":"0x55d398326f99059ff775485246999027b3197955","decimals":18,"swappable":true},{"address":"0xce24439f2d9c6a2289f741120fe202248b666666","decimals":18,"swappable":true}],"extra":"{\"CollateralReserves\":{\"token0RealReserves\":21753161842687,\"token1RealReserves\":15074633384656,\"token0ImaginaryReserves\":12269754811642053,\"token1ImaginaryReserves\":12263076279817529},\"DebtReserves\":{\"token0Debt\":4402499788215348,\"token1Debt\":6350452428203078,\"token0RealReserves\":6342646710739254,\"token1RealReserves\":4394694067798108,\"token0ImaginaryReserves\":3577312999863278946,\"token1ImaginaryReserves\":3575365046238818950},\"IsSwapAndArbitragePaused\":false,\"DexLimits\":{\"withdrawableToken0\":{\"available\":21753161842687789035,\"expandsTo\":21753161842687789035,\"expandDuration\":0},\"withdrawableToken1\":{\"available\":15074633384656294971,\"expandsTo\":15074633384656294971,\"expandDuration\":0},\"borrowableToken0\":{\"available\":151509452307824444307114,\"expandsTo\":151509452307824444307114,\"expandDuration\":0},\"borrowableToken1\":{\"available\":13977523618419729390436,\"expandsTo\":13977523618419729390436,\"expandDuration\":0}},\"CenterPrice\":999999999725139423651692544,\"chainState\":{\"rawSupply0\":21272565305456608768,\"rawSupply1\":14756414088281029632,\"rawBorrow0\":4262901303411643711488,\"rawBorrow1\":6148120947547518140416,\"supply0Interest\":true,\"supply1Interest\":true,\"borrow0Interest\":true,\"borrow1Interest\":true,\"supplyExPrice0\":1022592316927,\"supplyExPrice1\":1021564812052,\"borrowExPrice0\":1032747294593,\"borrowExPrice1\":1032909482813,\"geometricMean\":999999999725139423651692543,\"upperRange\":1003009026805556091927474968,\"lowerRange\":996999999725964005380737466,\"fee\":50,\"revenueCut\":99998750,\"colEnabled\":true,\"debtEnabled\":true,\"timestamp\":1796816623,\"userSupplyWord0\":57896044619049845103250011176616648707132023597389243673282608218298756253203,\"userSupplyWord1\":57896044619049845103250011176616648707132023597389243673290848481169861703697,\"userBorrowWord0\":57896154967825748481779791589182685773316836755655499556428684414818552213025,\"userBorrowWord1\":57896099969745996437028429703879097334852021278008608107034866627481160635939,\"configWord0\":47165768672316016451110495314846823522055221837578027663579,\"configWord1\":47158796054213057355441907199517623335989357300010501800205,\"totalAmountsWord0\":4570525386855259423352348075841292875232065240837817245975,\"totalAmountsWord1\":5405257331774787451700782628608481021651570045821583042835,\"configs2Word0\":0,\"configs2Word1\":0,\"maxUtilDex0\":10000,\"maxUtilDex1\":10000,\"liquidityBalance0\":184792089701477146935280,\"liquidityBalance1\":14106591789994153314121}}","staticExtra":"{\"dexReservesResolver\":\"0x05Bd8269A20C472b148246De20E6852091BF16Ff\",\"hasNative\":false,\"constants\":{\"liquidity\":\"0x52aa899454998be5b000ad077a46bbe360f4e497\",\"token0\":\"0x55d398326f99059ff775485246999027b3197955\",\"token1\":\"0xce24439f2d9c6a2289f741120fe202248b666666\",\"supplyToken0Slot\":\"0x65b896b3030333e16d8d1f40b553bdcb9f01770b2043798fa325798f5b3b6bc4\",\"borrowToken0Slot\":\"0x4962937a550e4068d6ab93fe9b5e96a945ffafdfba5cd0cdc2ad91f2a541f6ae\",\"supplyToken1Slot\":\"0x8ca6f3da35dbcea054a21a7f0a69e659c1849b73ace5a572880e4722016e6da6\",\"borrowToken1Slot\":\"0xb5d18ff972a5d648989d29d41f8e9b8809aae7f8a99d9620580145a4a1271335\",\"exchangePriceToken0Slot\":\"0xbe7e8b593c587757df43fe627f038bd050d64d2c83ba30ccdf91e18e298f9082\",\"exchangePriceToken1Slot\":\"0x3c9518cce8a844c345c682940d3e1fad05a8bde7a920bae3f3014721c7fa9d8c\"}}","blockNumber":138332651}`

func bscPool(t *testing.T, fixture string) entity.Pool {
	t.Helper()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(fixture), &ep))
	// The bsc fixtures are old-module deployments; a refresh persists OldModule=true (DetectModule
	// reads a reverting STORAGE_UPDATE_THRESHOLD probe). Stamp it so NewPoolSimulator, which trusts
	// the persisted flag, evolves them with old-module semantics.
	var ex PoolExtra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &ex))
	ex.ChainState.OldModule = true
	b, err := json.Marshal(ex)
	require.NoError(t, err)
	ep.Extra = string(b)
	return ep
}

func bscChainState(t *testing.T, ep entity.Pool) *ChainState {
	t.Helper()
	var ex PoolExtra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &ex))
	require.NotNil(t, ex.ChainState)
	// The bsc fixtures are old-module deployments (STORAGE_UPDATE_THRESHOLD reverts on their operate
	// impl, verified on chain); DetectModule would set OldModule=true and leave the threshold in the
	// config word. Pin that here so the fixture exercises the old-module math.
	ex.ChainState.OldModule = true
	return ex.ChainState
}

// testSetBits clears the bits outside keep and ORs val in at shift (fixture word construction).
func testSetBits(w *uint256.Int, keep, val *big.Int, shift uint) *uint256.Int {
	return big256.FromBig(new(big.Int).Or(new(big.Int).And(w.ToBig(), keep), new(big.Int).Lsh(val, shift)))
}

// bscSetPauseMode clears pause mode bits 254-255 on every non-zero user word and optionally sets a
// new mode. The bsc snapshots are user-paused on-chain (mode 2); clearing the bits isolates the
// old-module math under test from the pause gate (covered by TestEvolve_UserPaused).
func bscSetPauseMode(t *testing.T, ep entity.Pool, mode int64) entity.Pool {
	t.Helper()
	var ex PoolExtra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &ex))
	keep := new(uint256.Int).Not(new(uint256.Int).Lsh(uint256.NewInt(3), 254))
	for _, p := range []*uint256.Int{ex.ChainState.UserSupplyWord0, ex.ChainState.UserSupplyWord1,
		ex.ChainState.UserBorrowWord0, ex.ChainState.UserBorrowWord1} {
		if p != nil && !p.IsZero() {
			p.And(p, keep)
			if mode != 0 {
				p.Or(p, new(uint256.Int).Lsh(uint256.NewInt(uint64(mode)), 254))
			}
		}
	}
	b, err := json.Marshal(ex)
	require.NoError(t, err)
	ep.Extra = string(b)
	return ep
}
