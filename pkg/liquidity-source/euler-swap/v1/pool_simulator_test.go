package v1

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/euler-swap/internal/rpcreplay"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/euler-swap/shared"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

var (
	poolList = []string{
		`{"address":"0xe934cc9c5c49bbff0f8905c5bcfa65ce5e6de8a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1758977005,"reserves":["3612687139261","123358663000"],"tokens":[{"address":"0x00000000efe302beaa2b3e6e1b18d08d69a9012a","symbol":"AUSD","decimals":6,"swappable":true},{"address":"0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e","symbol":"USDC","decimals":6,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"2183529047595\",\"d\":\"0\",\"mD\":\"55409954444138\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"tB\":\"17406516508266\",\"eAA\":\"1387692615399\",\"dP\":\"999208320000\",\"vP\":[\"999208320000\",\"999699190000\"],\"vVP\":[\"999208320000\",\"999699190000\"],\"ltv\":[0,9000],\"vLtv\":[0,9000]},{\"c\":\"4036046080631\",\"d\":\"886742824999\",\"mD\":\"53132571159540\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"tB\":\"42831382759828\",\"eAA\":\"0\",\"dP\":\"999699190000\",\"vP\":[\"999208320000\",\"999699190000\"],\"vVP\":[\"999208320000\",\"999699190000\"],\"ltv\":[9000,0],\"vLtv\":[9000,0],\"iCE\":true},{\"d\":\"886742824999\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"dP\":\"999699190000\",\"vP\":[\"999208320000\",\"999699190000\"],\"vVP\":[\"999208320000\",\"999699190000\"],\"ltv\":[9000,0],\"vLtv\":[9000,0],\"iCE\":true}],\"cV\":\"0x39de0f00189306062d79edec6dca5bb6bfd108f9\",\"c\":[\"1387692615399\",\"0\"]}","staticExtra":"{\"v0\":\"0x2137568666f12fc5A026f5430Ae7194F1C1362aB\",\"v1\":\"0x39dE0f00189306062D79eDEC6DcA5bb6bFd108f9\",\"ea\":\"0xA925fE59719e1253751fad11Ee4C73BfEE1b9B72\",\"f\":\"3000000000000\",\"pf\":\"0\",\"er0\":\"2656931030680\",\"er1\":\"1079191996534\",\"px\":\"1000193\",\"py\":\"1000000\",\"cx\":\"999985520758315300\",\"cy\":\"999985520758315300\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0xddcbe30A761Edd2e19bba930A977475265F36Fa1\"}","blockNumber":69382196}`,
		`{"address":"0xe95aae4b43014396badffcd09918291c3d8da8a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1758977004,"reserves":["641800","1728514"],"tokens":[{"address":"0x00000000efe302beaa2b3e6e1b18d08d69a9012a","symbol":"AUSD","decimals":6,"swappable":true},{"address":"0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e","symbol":"USDC","decimals":6,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"2183529047595\",\"d\":\"0\",\"mD\":\"55409954444138\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"tB\":\"17406516508266\",\"eAA\":\"647266\",\"dP\":\"999208320000\",\"vP\":[\"999699190000\",\"999208320000\"],\"vVP\":[\"999208320000\",\"999699190000\"],\"ltv\":[9000,0],\"vLtv\":[0,9000]},{\"c\":\"4036046080631\",\"d\":\"0\",\"mD\":\"53132571159540\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"tB\":\"42831382759828\",\"eAA\":\"1758193\",\"dP\":\"999699190000\",\"vP\":[\"999699190000\",\"999208320000\"],\"vVP\":[\"999208320000\",\"999699190000\"],\"ltv\":[0,9000],\"vLtv\":[9000,0]},null],\"c\":[\"1758193\",\"647266\"]}","staticExtra":"{\"v0\":\"0x2137568666f12fc5A026f5430Ae7194F1C1362aB\",\"v1\":\"0x39dE0f00189306062D79eDEC6DcA5bb6bFd108f9\",\"ea\":\"0x75102A2309cd305c7457a72397d0bCC000C4e044\",\"f\":\"10000000000000\",\"pf\":\"0\",\"er0\":\"0\",\"er1\":\"2370244\",\"px\":\"1000000\",\"py\":\"1000088\",\"cx\":\"999950000000000000\",\"cy\":\"999950000000000000\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0xddcbe30A761Edd2e19bba930A977475265F36Fa1\"}","blockNumber":69382196}`,
		`{"address":"0xc96e5efa30d7e9705de171882044622ba0e068a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1758977004,"reserves":["8566470461","1966979421"],"tokens":[{"address":"0x00000000efe302beaa2b3e6e1b18d08d69a9012a","symbol":"AUSD","decimals":6,"swappable":true},{"address":"0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e","symbol":"USDC","decimals":6,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"2183529047595\",\"d\":\"0\",\"mD\":\"55409954444138\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"tB\":\"17406516508266\",\"eAA\":\"0\",\"dP\":\"999208320000\",\"vP\":[\"999699190000\",\"999208320000\"],\"vVP\":[\"999208320000\",\"999699190000\"],\"ltv\":[9000,0],\"vLtv\":[0,9000]},{\"c\":\"4036046080631\",\"d\":\"0\",\"mD\":\"53132571159540\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"tB\":\"42831382759828\",\"eAA\":\"0\",\"dP\":\"999699190000\",\"vP\":[\"999699190000\",\"999208320000\"],\"vVP\":[\"999208320000\",\"999699190000\"],\"ltv\":[0,9000],\"vLtv\":[9000,0]},null],\"c\":[\"0\",\"0\"]}","staticExtra":"{\"v0\":\"0x2137568666f12fc5A026f5430Ae7194F1C1362aB\",\"v1\":\"0x39dE0f00189306062D79eDEC6DcA5bb6bFd108f9\",\"ea\":\"0x541622F9093cFD45390d9354A31614e5BBEFcBd0\",\"f\":\"70000000000000\",\"pf\":\"0\",\"er0\":\"4919694774\",\"er1\":\"5613381207\",\"px\":\"1000000\",\"py\":\"1000084\",\"cx\":\"999990000000000000\",\"cy\":\"999990000000000000\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0xddcbe30A761Edd2e19bba930A977475265F36Fa1\"}","blockNumber":69382196}`,
		`{"address":"0xb21a2d348aa234eaadbe54b9f897da55c94128a8","exchange":"euler-swap","type":"euler-swap","timestamp":1758976889,"reserves":["770726182705","573785869166"],"tokens":[{"address":"0x176211869ca2b568f2a7d4ee941e073a821ee1ff","symbol":"USDC","decimals":6,"swappable":true},{"address":"0xaca92e438df0b2401ff60da7e4337b687a2435da","symbol":"mUSD","decimals":6,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"13156282077952\",\"d\":\"0\",\"mD\":\"55029412101035\",\"mW\":\"100000000000000\",\"tB\":\"51814305821012\",\"eAA\":\"131904555000\",\"dP\":\"999675110000\",\"vP\":[\"999675110000\",\"1000007960000\"],\"vVP\":[\"999675110000\",\"1000007960000\"],\"ltv\":[0,9000],\"vLtv\":[0,9000]},{\"c\":\"14696920107493\",\"d\":\"64341224805\",\"mD\":\"6617214231\",\"mW\":\"20000000000000\",\"tB\":\"10296462678275\",\"eAA\":\"0\",\"dP\":\"1000007960000\",\"vP\":[\"999675110000\",\"1000007960000\"],\"vVP\":[\"999675110000\",\"1000007960000\"],\"ltv\":[9000,0],\"vLtv\":[9000,0],\"iCE\":true},{\"d\":\"64341224805\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"dP\":\"1000007960000\",\"vP\":[\"999675110000\",\"1000007960000\"],\"vVP\":[\"999675110000\",\"1000007960000\"],\"ltv\":[9000,0],\"vLtv\":[9000,0],\"iCE\":true}],\"cV\":\"0xa7ada0d422a8b5fa4a7947f2cb0ee2d32435647d\",\"c\":[\"131904555000\",\"0\"]}","staticExtra":"{\"v0\":\"0xfB6448B96637d90FcF2E4Ad2c622A487d0496e6f\",\"v1\":\"0xA7ada0D422a8b5FA4A7947F2CB0eE2D32435647d\",\"ea\":\"0x7480908a8cCF339Aa35888fb2Bf056A3482B089b\",\"f\":\"25000000000000\",\"pf\":\"0\",\"er0\":\"754099352747\",\"er1\":\"590412478160\",\"px\":\"1000000\",\"py\":\"1000013\",\"cx\":\"999990000000000000\",\"cy\":\"999990000000000000\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0xd8CeCEe9A04eA3d941a959F68fb4486f23271d09\"}","blockNumber":23866419}`,
		`{"address":"0x0daa7a2eb668131e1b353aaa4cb2e0cf6b66e8a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1758976169,"reserves":["2000000000","2000000000"],"tokens":[{"address":"0x078d782b760474a361dda0af3839290b0ef57ad6","symbol":"USDC","decimals":6,"swappable":true},{"address":"0x4200000000000000000000000000000000000006","symbol":"WETH","decimals":18,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"633692842061\",\"d\":\"0\",\"mD\":\"142968037164078\",\"mW\":\"135000000000000\",\"tB\":\"6398269993860\",\"eAA\":\"0\",\"dP\":\"999745440000\",\"vP\":[\"999745440000\",\"3996\"],\"vVP\":[\"999745440000\",\"3996\"],\"ltv\":[0,8400],\"vLtv\":[0,8400]},{\"c\":\"286634179865276490710\",\"d\":\"0\",\"mD\":\"13326014643199570095130\",\"mW\":\"13500000000000000000000\",\"tB\":\"1387351176935153414159\",\"eAA\":\"0\",\"dP\":\"3996\",\"vP\":[\"999745440000\",\"3996\"],\"vVP\":[\"999745440000\",\"3996\"],\"ltv\":[8400,0],\"vLtv\":[8400,0]},null],\"c\":[\"0\",\"0\"]}","staticExtra":"{\"v0\":\"0x6eAe95ee783e4D862867C4e0E4c3f4B95AA682Ba\",\"v1\":\"0x1f3134C3f3f8AdD904B9635acBeFC0eA0D0E1ffC\",\"ea\":\"0x29d5ea019FA72B489C44F15b7E95771b399D37Ef\",\"f\":\"10000000000000000\",\"pf\":\"0\",\"er0\":\"2000000000\",\"er1\":\"2000000000\",\"px\":\"1000000000000000000\",\"py\":\"1000000000000000000\",\"cx\":\"970000000000000000\",\"cy\":\"970000000000000000\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0x2A1176964F5D7caE5406B627Bf6166664FE83c60\"}","blockNumber":28227809}`,
		`{"address":"0x4fd5691b59387c8a8857cfb7ff21a8ab80d468a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1759467837,"reserves":["9104412972181","1308782626335"],"tokens":[{"address":"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48","symbol":"USDC","decimals":6,"swappable":true},{"address":"0xdac17f958d2ee523a2206206994597c13d831ec7","symbol":"USDT","decimals":6,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"1634030603502\",\"d\":\"8699369666729\",\"mD\":\"58558807444541\",\"mW\":\"67500000000000\",\"tB\":\"14807161951956\",\"eAA\":\"0\",\"dP\":\"999725600000\",\"vP\":[\"999725600000\",\"1000400000000\"],\"vVP\":[\"999725600000\",\"1000400000000\"],\"ltv\":[0,9300],\"vLtv\":[0,9300],\"iCE\":true},{\"c\":\"3232808083027\",\"d\":\"0\",\"mD\":\"37076294613446\",\"mW\":\"45000000000000\",\"tB\":\"9690897303526\",\"eAA\":\"10776818245665\",\"dP\":\"1000400000000\",\"vP\":[\"999725600000\",\"1000400000000\"],\"vVP\":[\"999725600000\",\"1000400000000\"],\"ltv\":[9300,0],\"vLtv\":[9300,0]},{\"d\":\"8699369666729\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"dP\":\"999725600000\",\"vP\":[\"999725600000\",\"1000400000000\"],\"vVP\":[\"999725600000\",\"1000400000000\"],\"ltv\":[0,9300],\"vLtv\":[0,9300],\"iCE\":true}],\"cV\":\"0x797dd80692c3b2dadabce8e30c07fde5307d48a9\",\"c\":[\"0\",\"10776818245665\"]}","staticExtra":"{\"v0\":\"0x797DD80692c3b2dAdabCe8e30C07fDE5307D48a9\",\"v1\":\"0x313603FA690301b0CaeEf8069c065862f9162162\",\"ea\":\"0x0Afbf798467f9b3b97f90d05bF7df592D89A6cF6\",\"f\":\"1000000000000\",\"pf\":\"0\",\"er0\":\"5399367592314\",\"er1\":\"5012600096421\",\"px\":\"1000000\",\"py\":\"1000190\",\"cx\":\"999950000000000000\",\"cy\":\"999950000000000000\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0x0C9a3dd6b8F28529d72d7f9cE918D493519EE383\"}","blockNumber":23495040}`,
		`{"address":"0x288bcfd47ae7933b69a09cc0b5299d982cba68a8","exchange":"euler-swap","type":"euler-swap","timestamp":1760326571,"reserves":["316765972369","960359312079"],"tokens":[{"address":"0x176211869ca2b568f2a7d4ee941e073a821ee1ff","symbol":"USDC","decimals":6,"swappable":true},{"address":"0xaca92e438df0b2401ff60da7e4337b687a2435da","symbol":"mUSD","decimals":6,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"14691166787746\",\"d\":\"288188444290\",\"mD\":\"67497828715657\",\"mW\":\"100000000000000\",\"tB\":\"37811004496596\",\"eAA\":\"0\",\"dP\":\"999875590000\",\"vP\":[\"4157\",\"999875590000\",\"999100110000\"],\"vVP\":[\"999875590000\",\"999100110000\"],\"ltv\":[8000,0,9000],\"vLtv\":[0,9000],\"iCE\":true},{\"c\":\"50900480432174\",\"d\":\"0\",\"mD\":\"88137926323513\",\"mW\":\"100000000000000\",\"tB\":\"60961593244312\",\"eAA\":\"355698781371\",\"dP\":\"999100110000\",\"vP\":[\"4157\",\"999875590000\",\"999100110000\"],\"vVP\":[\"999875590000\",\"999100110000\"],\"ltv\":[8000,9000,0],\"vLtv\":[9000,0]},{\"d\":\"288188444290\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"dP\":\"999875590000\",\"vP\":[\"4157\",\"999875590000\",\"999100110000\"],\"vVP\":[\"999875590000\",\"999100110000\"],\"ltv\":[8000,0,9000],\"vLtv\":[0,9000],\"iCE\":true}],\"cV\":\"0xfb6448b96637d90fcf2e4ad2c622a487d0496e6f\",\"c\":[\"0\",\"0\",\"355698781371\"]}","staticExtra":"{\"v0\":\"0xfB6448B96637d90FcF2E4Ad2c622A487d0496e6f\",\"v1\":\"0xA7ada0D422a8b5FA4A7947F2CB0eE2D32435647d\",\"ea\":\"0xf6ee1A630BC3ecd8c3FB11520d5952031D7b4C25\",\"f\":\"169000000000000\",\"pf\":\"0\",\"er0\":\"671945814294\",\"er1\":\"605193433695\",\"px\":\"1000000\",\"py\":\"1000049\",\"cx\":\"999991363295386300\",\"cy\":\"999991363295386300\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0xd8CeCEe9A04eA3d941a959F68fb4486f23271d09\"}","blockNumber":24470690}`,
		`{"address":"0x7905513a79bc3cd8905c63172f6cf8fdfdd968a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1776932339,"reserves":["373728340385561521111","37704577731"],"tokens":[{"address":"0x66bcf6151d5558afb47c38b20663589843156078","symbol":"liUSD-4w","decimals":18,"swappable":true},{"address":"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48","symbol":"USDC","decimals":6,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"0\",\"d\":\"0\",\"mD\":\"5192296858534827628530496329220095\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"tB\":\"0\",\"eAA\":\"0\",\"dP\":\"1\",\"vP\":[\"1\",\"1000000000000\"],\"vVP\":[\"1\",\"1000000000000\"],\"ltv\":[0,0],\"vLtv\":[0,0]},{\"c\":\"174974999462\",\"d\":\"0\",\"mD\":\"5192296858534827628530321354220633\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"tB\":\"0\",\"eAA\":\"4974999462\",\"dP\":\"1000000000000\",\"vP\":[\"1\",\"1000000000000\"],\"vVP\":[\"1\",\"1000000000000\"],\"ltv\":[8600,0],\"vLtv\":[8600,0]},null],\"c\":[\"0\",\"4974999462\"]}","staticExtra":"{\"v0\":\"0x28dc636aE2f48065AF67A7c92fAb195D6caCe8cB\",\"v1\":\"0x8bE237254C0832ff642aD0cB2bdfB8f79D7c7b1a\",\"ea\":\"0x416C6013260F0762C500F1F48dB5e403Bf293367\",\"f\":\"1250000000000000\",\"pf\":\"0\",\"er0\":\"373728340385561521111\",\"er1\":\"37704577731\",\"px\":\"1184377\",\"py\":\"1000000000000000000\",\"cx\":\"900000000000000000\",\"cy\":\"998000000000000000\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0x0C9a3dd6b8F28529d72d7f9cE918D493519EE383\"}","blockNumber":24941401}`,
	}
)

func TestCalcAmountOut(t *testing.T) {
	t.Parallel()
	t.Run("swap USDC -> mUSD", func(t *testing.T) {
		amountIn, _ := new(big.Int).SetString("1000000", 10)

		tokenAmountIn := poolpkg.TokenAmount{
			Token:  "0x176211869ca2b568f2a7d4ee941e073a821ee1ff",
			Amount: amountIn,
		}
		tokenOut := "0xaca92e438df0b2401ff60da7e4337b687a2435da"

		expectedAmountOut := "999960"

		var pool entity.Pool
		err := json.Unmarshal([]byte(poolList[3]), &pool)
		require.Nil(t, err)

		s, err := NewPoolSimulator(pool)
		require.Nil(t, err)

		result, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
			return testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: tokenAmountIn,
				TokenOut:      tokenOut,
			})
		})

		require.Nil(t, err)
		require.Equal(t, expectedAmountOut, result.TokenAmountOut.Amount.String())
	})

	t.Run("swap mUSD -> USDC", func(t *testing.T) {
		amountIn, _ := new(big.Int).SetString("1000000", 10)

		tokenAmountIn := poolpkg.TokenAmount{
			Token:  "0xaca92e438df0b2401ff60da7e4337b687a2435da",
			Amount: amountIn,
		}
		tokenOut := "0x176211869ca2b568f2a7d4ee941e073a821ee1ff"

		expectedAmountOut := "999988"

		var pool entity.Pool
		err := json.Unmarshal([]byte(poolList[3]), &pool)
		require.Nil(t, err)

		s, err := NewPoolSimulator(pool)
		require.Nil(t, err)

		result, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
			return testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: tokenAmountIn,
				TokenOut:      tokenOut,
			})
		})

		require.Nil(t, err)
		require.Equal(t, expectedAmountOut, result.TokenAmountOut.Amount.String())
	})

	t.Run("swap mUSD -> USDC : swap limit exceed", func(t *testing.T) {
		amountIn, _ := new(big.Int).SetString("100000000000000", 10)

		tokenAmountIn := poolpkg.TokenAmount{
			Token:  "0xaca92e438df0b2401ff60da7e4337b687a2435da",
			Amount: amountIn,
		}
		tokenOut := "0x176211869ca2b568f2a7d4ee941e073a821ee1ff"

		var pool entity.Pool
		err := json.Unmarshal([]byte(poolList[3]), &pool)
		require.Nil(t, err)

		s, err := NewPoolSimulator(pool)
		require.Nil(t, err)

		result, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
			return testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: tokenAmountIn,
				TokenOut:      tokenOut,
			})
		})

		require.Nil(t, result)
		require.ErrorIs(t, err, shared.ErrSwapLimitExceeded)
	})

	t.Run("swap USDC -> mUSD : swap limit exceeded", func(t *testing.T) {
		amountIn, _ := new(big.Int).SetString("100000000000000", 10)

		tokenAmountIn := poolpkg.TokenAmount{
			Token:  "0x176211869ca2b568f2a7d4ee941e073a821ee1ff",
			Amount: amountIn,
		}
		tokenOut := "0xaca92e438df0b2401ff60da7e4337b687a2435da"

		var pool entity.Pool
		err := json.Unmarshal([]byte(poolList[3]), &pool)
		require.Nil(t, err)

		s, err := NewPoolSimulator(pool)
		require.Nil(t, err)

		result, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
			return testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: tokenAmountIn,
				TokenOut:      tokenOut,
			})
		})

		require.Nil(t, result)
		require.ErrorIs(t, err, shared.ErrSwapLimitExceeded)
	})
}

func TestCalcAmountIn(t *testing.T) {
	t.Parallel()

	var pool entity.Pool
	err := json.Unmarshal([]byte(poolList[1]), &pool)
	require.Nil(t, err)

	poolSim, err := NewPoolSimulator(pool)
	require.Nil(t, err)

	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: poolSim})
}

func TestSwapEdgeCases(t *testing.T) {
	t.Parallel()

	poolStr := `{"address":"0x98e48d708f52d29f0f09be157f597d062747e8a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1752145833,"reserves":["10392721374273","52156542521336"],"tokens":[{"address":"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48","symbol":"USDC","decimals":6,"swappable":true},{"address":"0xdac17f958d2ee523a2206206994597c13d831ec7","symbol":"USDT","decimals":6,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"17271279289973\",\"d\":\"19814269629134\",\"mD\":\"22900683055346\",\"mW\":\"67500000000000\",\"tB\":\"34828037654680\",\"eAA\":\"0\"},{\"c\":\"5674807873177\",\"d\":\"0\",\"mD\":\"18864221709050\",\"mW\":\"45000000000000\",\"tB\":\"25460970417772\",\"eAA\":\"21967163791256\"}]}","staticExtra":"{\"v0\":\"0x797DD80692c3b2dAdabCe8e30C07fDE5307D48a9\",\"v1\":\"0x313603FA690301b0CaeEf8069c065862f9162162\",\"ea\":\"0x0Afbf798467F9b3b97F90d05bF7df592D89A6cF6\",\"f\":\"5000000000000\",\"pf\":\"0\",\"er0\":\"32380768989027\",\"er1\":\"30176535964462\",\"px\":\"1000000\",\"py\":\"1000387\",\"cx\":\"999990000000000000\",\"cy\":\"999999000000000000\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0x0C9a3dd6b8F28529d72d7f9cE918D493519EE383\"}","blockNumber":22888393}`

	var pool entity.Pool
	err := json.Unmarshal([]byte(poolStr), &pool)
	require.Nil(t, err)

	testCases := []struct {
		name        string
		amountIn    string
		description string
		expectError bool
	}{
		{
			name:        "Exact amount at MaxDeposit limit",
			amountIn:    "22900683055346", // Exactly MaxDeposit
			description: "Should fail when amount equals MaxDeposit (due to fees)",
			expectError: true,
		},
		{
			name:        "Amount exceeds MaxDeposit by 1",
			amountIn:    "22900683055347", // MaxDeposit + 1
			description: "Should fail when amount exceeds MaxDeposit",
			expectError: true,
		},
		{
			name:        "Amount exceeds MaxWithdraw",
			amountIn:    "45000000000001", // MaxWithdraw + 1
			description: "Should fail when output amount exceeds MaxWithdraw",
			expectError: true,
		},
		{
			name:        "Amount exceeds Cash balance",
			amountIn:    "10000000000000", // Very large amount that will exceed cash
			description: "Should fail when output amount exceeds Cash",
			expectError: true,
		},
		{
			name:        "Amount exceeds reserves",
			amountIn:    "52156542521337", // Reserve1 + 1
			description: "Should fail when output amount exceeds reserves",
			expectError: true,
		},
		{
			name:        "Very small amount (1 wei)",
			amountIn:    "1",
			description: "Should handle very small amounts",
			expectError: false,
		},
		{
			name:        "Amount causing curve violation",
			amountIn:    "50000000000000", // Very large amount
			description: "Should fail due to curve violation",
			expectError: true,
		},
		{
			name:        "Amount at borrow limit",
			amountIn:    "21967163791256", // Exactly EulerAccountAssets
			description: "Should fail when using exact available balance (due to fees)",
			expectError: true,
		},
		{
			name:        "Amount exceeds borrow limit",
			amountIn:    "21967163791257", // EulerAccountAssets + 1
			description: "Should fail when exceeding borrow limit",
			expectError: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			poolSim, err := NewPoolSimulator(pool)
			require.Nil(t, err)

			amountIn, _ := new(big.Int).SetString(tc.amountIn, 10)
			tokenAmountIn := poolpkg.TokenAmount{
				Token:  "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
				Amount: amountIn,
			}
			tokenOut := "0xdac17f958d2ee523a2206206994597c13d831ec7"

			result, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
				return testutil.LegacySim{IPoolSim: poolSim}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: tokenAmountIn,
					TokenOut:      tokenOut,
				})
			})

			if tc.expectError {
				require.NotNil(t, err, "Expected error for: %s", tc.description)
				t.Logf("Expected error occurred: %v", err)
			} else {
				require.Nil(t, err, "Expected success for: %s", tc.description)
				require.NotNil(t, result, "Expected result for: %s", tc.description)
				require.Greater(t, result.TokenAmountOut.Amount.Cmp(big.NewInt(0)), 0, "Expected positive output amount")
				t.Logf("Success: input=%s, output=%s", tc.amountIn, result.TokenAmountOut.Amount.String())
			}
		})
	}
}

func TestReverseSwap(t *testing.T) {
	t.Parallel()

	// Test cases: [poolId, amountIn, description]
	testCases := []struct {
		poolId      int
		amountIn    string
		description string
	}{
		{0, "1000000000", "AUSD-USDC (Small reserves)"},
		{1, "1000000000", "AUSD-USDC (Medium reserves)"},
		{3, "1000000000", "USDC-mUSD (Small amount)"},
		{3, "10000000000", "USDC-mUSD (Large amount)"},
		{5, "1000000", "USDC-USDT (Small amount)"},
		{5, "1000000000", "USDC-USDT (Medium amount)"},
		{5, "10000000000000", "USDC-USDT (Large amount)"},
	}

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			var pool entity.Pool
			err := json.Unmarshal([]byte(poolList[tc.poolId]), &pool)
			require.Nil(t, err, "Failed to parse pool data for %s", tc.description)

			s, err := NewPoolSimulator(pool)
			require.Nil(t, err, "Failed to create simulator for %s", tc.description)

			amountIn, _ := new(big.Int).SetString(tc.amountIn, 10)
			tokenAmountIn := poolpkg.TokenAmount{
				Token:  pool.Tokens[0].Address,
				Amount: amountIn,
			}

			// Forward swap
			forwardResult, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
				return testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: tokenAmountIn,
					TokenOut:      pool.Tokens[1].Address,
				})
			})

			require.Nil(t, err, "Forward swap failed for %s", tc.description)
			require.NotNil(t, forwardResult, "Forward result is nil for %s", tc.description)

			// Reverse swap
			reverseResult, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
				return testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: *forwardResult.TokenAmountOut,
					TokenOut:      pool.Tokens[0].Address,
				})
			})

			require.Nil(t, err, "Reverse swap failed for %s", tc.description)
			require.NotNil(t, reverseResult, "Reverse result is nil for %s", tc.description)

			require.Less(t, reverseResult.TokenAmountOut.Amount.Cmp(amountIn), 0,
				"Reverse swap should return less than original due to fees for %s", tc.description)
			require.Greater(t, reverseResult.TokenAmountOut.Amount.Cmp(big.NewInt(0)), 0,
				"Reverse swap should return positive amount for %s", tc.description)

			t.Logf("Swap reversibility verified for %s: forward=%s, reverse=%s",
				tc.description, forwardResult.TokenAmountOut.Amount.String(), reverseResult.TokenAmountOut.Amount.String())
		})
	}
}

func TestMergeSwaps(t *testing.T) {
	// Test cases: [poolId, amountIn, direction]
	testCases := []struct {
		poolId    int
		amountIn  string
		direction string
	}{
		{0, "1000000000", "0->1"},
		{0, "1000000000", "1->0"},
		{1, "200000000000000", "0->1"},
		{1, "200000000000000", "1->0"},
		{2, "200000000000000", "0->1"},
		{2, "200000000000000", "1->0"},
		{3, "200000000000000", "0->1"},
		{3, "200000000000000", "1->0"},
		{4, "25595147392", "1->0"},
		{6, "1000000000000", "1->0"},
		{6, "1000000000000", "0->1"},
		{7, "20000000000000000000000", "0->1"},
	}

	for _, tc := range testCases {
		t.Run(tc.direction, func(t *testing.T) {
			var pool entity.Pool
			err := json.Unmarshal([]byte(poolList[tc.poolId]), &pool)
			require.Nil(t, err)

			tokenIn, tokenOut := 0, 1
			if tc.direction == "1->0" {
				tokenIn, tokenOut = 1, 0
			}

			// Single swap
			singlePool, err := NewPoolSimulator(pool)
			require.Nil(t, err)

			amountIn, _ := new(big.Int).SetString(tc.amountIn, 10)
			tokenAmountIn := poolpkg.TokenAmount{
				Token:  pool.Tokens[tokenIn].Address,
				Amount: amountIn,
			}
			tokenOutAddr := pool.Tokens[tokenOut].Address

			singleResult, singleErr := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
				return testutil.LegacySim{IPoolSim: singlePool}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: tokenAmountIn,
					TokenOut:      tokenOutAddr,
				})
			})

			// Chunked swaps (20 chunks)
			chunkedPool, err := NewPoolSimulator(pool)
			require.Nil(t, err)

			chunkAmount := new(big.Int).Div(amountIn, big.NewInt(20))
			var totalAmountOut *big.Int
			var chunkedErr error

			for range 20 {
				chunkTokenAmountIn := poolpkg.TokenAmount{
					Token:  pool.Tokens[tokenIn].Address,
					Amount: chunkAmount,
				}

				chunkResult, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
					return testutil.LegacySim{IPoolSim: chunkedPool}.CalcAmountOut(testutil.CalcAmountOutParams{
						TokenAmountIn: chunkTokenAmountIn,
						TokenOut:      tokenOutAddr,
					})
				})

				if err != nil {
					chunkedErr = err
					break
				}

				testutil.LegacySim{IPoolSim: chunkedPool}.UpdateBalance(testutil.UpdateBalanceParams{
					SwapInfo:       chunkResult.SwapInfo,
					TokenAmountIn:  chunkTokenAmountIn,
					TokenAmountOut: *chunkResult.TokenAmountOut,
				})

				if totalAmountOut == nil {
					totalAmountOut = chunkResult.TokenAmountOut.Amount
				} else {
					totalAmountOut.Add(totalAmountOut, chunkResult.TokenAmountOut.Amount)
				}
			}

			if singleErr != nil {
				require.NotNil(t, chunkedErr, "Single swap failed but chunked swap succeeded")
				t.Logf("Both processes failed as expected: %v", singleErr)
			} else {
				require.Nil(t, chunkedErr, "Single swap succeeded but chunked swap failed")
				require.NotNil(t, totalAmountOut, "Chunked swap should have produced output")

				diff := new(big.Int).Sub(singleResult.TokenAmountOut.Amount, totalAmountOut)
				diff.Abs(diff)

				// Allow 1% difference due to rounding in chunked calculations
				maxDiff := new(big.Int).Div(singleResult.TokenAmountOut.Amount, big.NewInt(100))
				require.LessOrEqual(t, diff.Cmp(maxDiff), 0,
					"Results differ too much. Single: %s, Chunked: %s",
					singleResult.TokenAmountOut.Amount.String(),
					totalAmountOut.String())

				t.Logf("Both processes succeeded. Single: %s, Chunked: %s",
					singleResult.TokenAmountOut.Amount.String(),
					totalAmountOut.String())
			}
		})
	}
}

// TestAccountLiquidityMatchesChain tracks the BSC USDT/USDC pool 0xcc1713f8 at block 131600018 from a fixture of the
// node's answers and quotes the swaps that were sent to it on a fork of that block. The pool's account holds 56.8
// USDT of collateral (LTV 0.895) against 51.07 USDC of debt, just short of its borrowing limit, so the chain executes
// a swap only if it leaves the account healthy: a USDC repayment of 3 or more, or a 100 USDT deposit. The expected
// amounts are the chain's computeQuote, which those swaps received.
func TestAccountLiquidityMatchesChain(t *testing.T) {
	const (
		usdt = "0x55d398326f99059ff775485246999027b3197955"
		usdc = "0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d"
	)
	srv := rpcreplay.New(t, "testdata/bsc-131600018-0xcc1713f8.json")
	ctx := context.Background()
	client := srv.Client()
	cfg := shared.Config{DexID: DexType}
	pools, err := NewPoolsListUpdater(&cfg, client).initPools(ctx,
		[]common.Address{common.HexToAddress("0xcc1713f8220fae2d63215a3f81ef95981423e8a8")})
	require.NoError(t, err)
	tracker, err := NewPoolTracker(&cfg, client)
	require.NoError(t, err)
	tracked, err := tracker.GetNewPoolState(ctx, pools[0], poolpkg.GetNewPoolStateParams{})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(tracked)
	require.NoError(t, err)

	for _, tc := range []struct {
		name, in, out, amount string
		want                  string // amount out, or "" for a swap the chain reverts with E_AccountLiquidity()
	}{
		{"USDT->USDC 0.001", usdt, usdc, "1000000000000000", ""},
		{"USDT->USDC 1", usdt, usdc, "1000000000000000000", ""},
		{"USDT->USDC 10", usdt, usdc, "10000000000000000000", ""},
		{"USDT->USDC 100", usdt, usdc, "100000000000000000000", "37704795968373227860"},
		{"USDC->USDT 0.001", usdc, usdt, "1000000000000000", ""},
		{"USDC->USDT 1", usdc, usdt, "1000000000000000000", ""},
		// The chain executes it, but it leaves the account 0.07% inside its limit, within the simulator's 0.1%
		// safety buffer (shared.BufferSwapLimit), which the simulator keeps.
		{"USDC->USDT 3", usdc, usdt, "3000000000000000000", ""},
		{"USDC->USDT 5", usdc, usdt, "5000000000000000000", "4999950254330027036"},
		{"USDC->USDT 10", usdc, usdt, "10000000000000000000", "9999900440391447660"},
		{"USDC->USDT 100", usdc, usdt, "100000000000000000000", "99998999991816760778"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			amount, _ := new(big.Int).SetString(tc.amount, 10)
			res, err := testutil.LegacySim{IPoolSim: sim.CloneState()}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{Token: tc.in, Amount: amount}, TokenOut: tc.out})
			if tc.want == "" {
				require.ErrorIs(t, err, shared.ErrInsolvency)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, res.TokenAmountOut.Amount.String())
		})
	}
}

// BSC USDT/USDC pool 0xcc1713f8220fae2d63215a3f81ef95981423e8a8 at block 129893771. Both tokens
// have 18 decimals and trade just under $1 in an 18-decimal USD unit of account, so the tracker's
// integer price per smallest unit stored every price as 0. On chain the account was already short
// (accountLiquidity: collateral 50.76e18 against liability 50.99e18), and a swap that borrowed
// 37.49 USDC reverted with E_AccountLiquidity().
const (
	// The state as the old tracker stored it, every price 0.
	bscPoolZeroPrices = `{"address":"0xcc1713f8220fae2d63215a3f81ef95981423e8a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1793016020,"reserves":["143741528331920456144","37704797652000596970"],"tokens":[{"address":"0x55d398326f99059ff775485246999027b3197955","symbol":"USDT","decimals":18,"swappable":true},{"address":"0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d","symbol":"USDC","decimals":18,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"266188492289379352624\",\"d\":\"0\",\"mD\":\"999999727319232448563371160\",\"mW\":\"90000000000000000000000000\",\"tB\":\"6492275262057276215\",\"eAA\":\"56201780840218639942\",\"dP\":\"0\",\"vP\":[\"0\",\"0\"],\"vVP\":[\"0\",\"0\"],\"ltv\":[0,8950],\"vLtv\":[0,8950]},{\"c\":\"78896164864146966942\",\"d\":\"51004790140486581633\",\"mD\":\"99999869801676664173203842\",\"mW\":\"90000000000000000000000000\",\"tB\":\"51302158471679829215\",\"eAA\":\"0\",\"dP\":\"0\",\"vP\":[\"0\",\"0\"],\"vVP\":[\"0\",\"0\"],\"ltv\":[8950,0],\"vLtv\":[8950,0],\"iCE\":true},{\"d\":\"51004790140486581633\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"dP\":\"0\",\"vP\":[\"0\",\"0\"],\"vVP\":[\"0\",\"0\"],\"ltv\":[8950,0],\"vLtv\":[8950,0],\"iCE\":true}],\"cV\":\"0xd98125a23faeb48180e33ca6eef8f128e07418d1\",\"c\":[\"56201780840218639942\",\"0\"]}","staticExtra":"{\"v0\":\"0xe54DFfd36177975938A3873e522dEE535ADebe01\",\"v1\":\"0xD98125a23fAeb48180e33cA6Eef8F128E07418d1\",\"ea\":\"0xdCE0AddCAC50219Fcdf880FdE579FD0969Ba1851\",\"f\":\"10000000000000\",\"pf\":\"0\",\"er0\":\"95714285714285740000\",\"er1\":\"85732039396692070000\",\"px\":\"1000000000000000000\",\"py\":\"1000000000000000000\",\"cx\":\"999999985730546800\",\"cy\":\"999999985730546800\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0xb2E5a73CeE08593d1a076a2AE7A6e02925a640ea\"}","blockNumber":129893771}`
	// The state with the prices the tracker stores with shared.QuotePrice: the vaults' oracle
	// quoted 1e18 USDT at 0.99848e18 and 1e18 USDC at 0.9997655e18.
	bscPoolUnitPrices = `{"address":"0xcc1713f8220fae2d63215a3f81ef95981423e8a8","exchange":"uniswap-v4-euler","type":"euler-swap","timestamp":1793016020,"reserves":["143741528331920456144","37704797652000596970"],"tokens":[{"address":"0x55d398326f99059ff775485246999027b3197955","symbol":"USDT","decimals":18,"swappable":true},{"address":"0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d","symbol":"USDC","decimals":18,"swappable":true}],"extra":"{\"p\":1,\"v\":[{\"c\":\"266188492289379352624\",\"d\":\"0\",\"mD\":\"999999727319232448563371160\",\"mW\":\"90000000000000000000000000\",\"tB\":\"6492275262057276215\",\"eAA\":\"56201780840218639942\",\"dP\":\"998480000000000000\",\"vP\":[\"998480000000000000\",\"999765500000000000\"],\"vVP\":[\"998480000000000000\",\"999765500000000000\"],\"ltv\":[0,8950],\"vLtv\":[0,8950]},{\"c\":\"78896164864146966942\",\"d\":\"51004790140486581633\",\"mD\":\"99999869801676664173203842\",\"mW\":\"90000000000000000000000000\",\"tB\":\"51302158471679829215\",\"eAA\":\"0\",\"dP\":\"999765500000000000\",\"vP\":[\"998480000000000000\",\"999765500000000000\"],\"vVP\":[\"998480000000000000\",\"999765500000000000\"],\"ltv\":[8950,0],\"vLtv\":[8950,0],\"iCE\":true},{\"d\":\"51004790140486581633\",\"mW\":\"115792089237316195423570985008687907853269984665640564039457584007913129639935\",\"dP\":\"999765500000000000\",\"vP\":[\"998480000000000000\",\"999765500000000000\"],\"vVP\":[\"998480000000000000\",\"999765500000000000\"],\"ltv\":[8950,0],\"vLtv\":[8950,0],\"iCE\":true}],\"cV\":\"0xd98125a23faeb48180e33ca6eef8f128e07418d1\",\"c\":[\"56201780840218639942\",\"0\"]}","staticExtra":"{\"v0\":\"0xe54DFfd36177975938A3873e522dEE535ADebe01\",\"v1\":\"0xD98125a23fAeb48180e33cA6Eef8F128E07418d1\",\"ea\":\"0xdCE0AddCAC50219Fcdf880FdE579FD0969Ba1851\",\"f\":\"10000000000000\",\"pf\":\"0\",\"er0\":\"95714285714285740000\",\"er1\":\"85732039396692070000\",\"px\":\"1000000000000000000\",\"py\":\"1000000000000000000\",\"cx\":\"999999985730546800\",\"cy\":\"999999985730546800\",\"pfr\":\"0x0000000000000000000000000000000000000000\",\"evc\":\"0xb2E5a73CeE08593d1a076a2AE7A6e02925a640ea\"}","blockNumber":129893771}`

	bscUSDT = "0x55d398326f99059ff775485246999027b3197955"
	bscUSDC = "0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d"
)

func bscPool(t *testing.T, raw string) *PoolSimulator {
	t.Helper()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(raw), &p))
	s, err := NewPoolSimulator(p)
	require.NoError(t, err)
	return s
}

func calc(s *PoolSimulator, tokenIn, tokenOut, amount string) error {
	amt, _ := new(big.Int).SetString(amount, 10)
	_, err := testutil.LegacySim{IPoolSim: s}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: amt},
		TokenOut:      tokenOut,
	})
	return err
}

func TestSolvencyWithUnitPrices(t *testing.T) {
	t.Parallel()
	s := bscPool(t, bscPoolUnitPrices)

	// The swap that reverted on chain borrows USDC past the account's liquidity.
	require.ErrorIs(t, calc(s, bscUSDT, bscUSDC, "37487854184952442515"), shared.ErrInsolvency)

	// Selling USDC repays the controller vault's debt: no borrow, no solvency limit.
	require.NoError(t, calc(s, bscUSDC, bscUSDT, "10000000000000000000"))
}

// A borrow the simulator cannot price is refused, as on chain, where the vault prices the liability
// with its oracle: state written before the trackers quoted QuoteAmount (every price 0) or with a failed quote.
func TestSolvencyWithoutDebtPrice(t *testing.T) {
	t.Parallel()
	s := bscPool(t, bscPoolZeroPrices)

	require.ErrorIs(t, calc(s, bscUSDT, bscUSDC, "37487854184952442515"), shared.ErrInsolvency)
	// Repaying part of the debt leaves a liability to price, so it is refused too.
	require.ErrorIs(t, calc(s, bscUSDC, bscUSDT, "10000000000000000000"), shared.ErrInsolvency)
	// Repaying all of it (51.0 USDC) leaves none: nothing to price.
	require.NoError(t, calc(s, bscUSDC, bscUSDT, "52000000000000000000"))
}
