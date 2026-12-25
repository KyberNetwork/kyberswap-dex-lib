package fxdx

import (
	"math/big"
	"os"
	"slices"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	cbETH = "0x2ae3f1ec7f1f5012cfeab0185bfc7aa3cf0dec22"
	usdbc = "0xd9aaec86b65d86f6a7b5b1b0c42ffa531710b6ca"
	dai   = "0x50c5725949a6f0c72e6c4a641f24049a917db0cb"
	usdc  = "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
)

// newVaultPoolSimulator loads the state pool-service stored for the base vault at block 67638882. Governance had moved
// the tokens out through upgradeVault, so poolAmounts and tokenBalances far exceed the ERC20 balances.
func newVaultPoolSimulator(t *testing.T) *PoolSimulator {
	t.Helper()

	data, err := os.ReadFile("testdata/vault_0x1ce0ebd2.json")
	require.NoError(t, err)

	var poolEntity entity.Pool
	require.NoError(t, json.Unmarshal(data, &poolEntity))

	poolSim, err := NewPoolSimulator(poolEntity)
	require.NoError(t, err)

	return poolSim
}

func TestCalcAmountOutMatchesVaultTokenBalances(t *testing.T) {
	t.Parallel()

	// Chain results come from Router.swap at block 67638882 with the sender funded by state overrides.
	// The vault credits balanceOf(tokenIn) growth over tokenBalances(tokenIn), and pays out of balanceOf(tokenOut).
	testcases := []struct {
		name      string
		tokenIn   string
		amountIn  string
		amountOut string
		err       error
	}{
		{
			name:     "cbETH in below tokenBalances gap",
			tokenIn:  cbETH,
			amountIn: "14645000000000000",
			err:      ErrVaultTransferInUnderflow,
		},
		{
			name:     "cbETH in equal to tokenBalances gap",
			tokenIn:  cbETH,
			amountIn: "29290000000000001",
			err:      ErrVaultInvalidAmountIn,
		},
		{
			name:      "cbETH in one wei above tokenBalances gap",
			tokenIn:   cbETH,
			amountIn:  "29290000000000002",
			amountOut: "1485",
		},
		{
			name:      "cbETH in pays out within DAI balance",
			tokenIn:   cbETH,
			amountIn:  "29366765164639539",
			amountOut: "114086083964856773",
		},
		{
			name:     "cbETH in pays out more than DAI balance",
			tokenIn:  cbETH,
			amountIn: "29453185957359913",
			err:      ErrVaultInsufficientTokenBalance,
		},
		{
			name:     "cbETH in pays out more than poolAmounts",
			tokenIn:  cbETH,
			amountIn: "1000000000000000000000",
			err:      ErrVaultPoolAmountExceeded,
		},
		{
			name:     "USDC in below tokenBalances gap",
			tokenIn:  usdc,
			amountIn: "71000000",
			err:      ErrVaultTransferInUnderflow,
		},
		{
			name:     "USDC in equal to tokenBalances gap",
			tokenIn:  usdc,
			amountIn: "142000000",
			err:      ErrVaultInvalidAmountIn,
		},
		{
			// the chain pays 0 here; a zero-output quote must be an error
			name:     "USDC in one wei above tokenBalances gap",
			tokenIn:  usdc,
			amountIn: "142000001",
			err:      ErrAmountOutZero,
		},
		{
			name:      "USDC in pays out within DAI balance",
			tokenIn:   usdc,
			amountIn:  "142126252",
			amountOut: "114085800000000000",
		},
		{
			name:     "1000 USDC in pays out more than DAI balance",
			tokenIn:  usdc,
			amountIn: "1000000000",
			err:      ErrVaultInsufficientTokenBalance,
		},
		{
			name:     "USDbC in below tokenBalances gap",
			tokenIn:  usdbc,
			amountIn: "15500000",
			err:      ErrVaultTransferInUnderflow,
		},
		{
			name:     "USDbC in equal to tokenBalances gap",
			tokenIn:  usdbc,
			amountIn: "31000000",
			err:      ErrVaultInvalidAmountIn,
		},
		{
			// the chain pays 0 here; a zero-output quote must be an error
			name:     "USDbC in one wei above tokenBalances gap",
			tokenIn:  usdbc,
			amountIn: "31000001",
			err:      ErrAmountOutZero,
		},
		{
			name:      "USDbC in pays out within DAI balance",
			tokenIn:   usdbc,
			amountIn:  "31126252",
			amountOut: "114085800000000000",
		},
		{
			name:     "1000 USDbC in pays out more than DAI balance",
			tokenIn:  usdbc,
			amountIn: "1000000000",
			err:      ErrVaultInsufficientTokenBalance,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			poolSim := newVaultPoolSimulator(t)

			result, err := legacyQuote(poolSim, testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: bignumber.NewBig10(tc.amountIn)},
				TokenOut:      dai,
			})
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.Nil(t, result)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.amountOut, result.TokenAmountOut.Amount.String())
		})
	}
}

// newVaultPoolSimulatorWithoutBalances loads the same fixture with the balance fields removed from the stored Extra,
// as pool-service versions before this change wrote it (or as a failed balanceOf read leaves it).
func newVaultPoolSimulatorWithoutBalances(t *testing.T, keep ...string) *PoolSimulator {
	t.Helper()

	data, err := os.ReadFile("testdata/vault_0x1ce0ebd2.json")
	require.NoError(t, err)

	var poolEntity entity.Pool
	require.NoError(t, json.Unmarshal(data, &poolEntity))

	var extra map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(poolEntity.Extra), &extra))
	var vault map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(extra["vault"], &vault))
	for _, field := range []string{"tokenBalances", "balances"} {
		if !slices.Contains(keep, field) {
			delete(vault, field)
		}
	}
	vaultJSON, err := json.Marshal(vault)
	require.NoError(t, err)
	extra["vault"] = vaultJSON
	extraJSON, err := json.Marshal(extra)
	require.NoError(t, err)
	poolEntity.Extra = string(extraJSON)

	poolSim, err := NewPoolSimulator(poolEntity)
	require.NoError(t, err)

	return poolSim
}

func TestCalcAmountOutWithoutBalanceData(t *testing.T) {
	t.Parallel()

	// quotes of the simulator before this change, on the same state: the full input is credited and the payout is
	// only bounded by poolAmounts
	testcases := []struct {
		tokenIn   string
		amountIn  string
		amountOut string
	}{
		{cbETH, "14645000000000000", "21764959503581712984"},
		{cbETH, "29366765164639539", "43644005091128284229"},
		{usdc, "1000000000", "903637468989000000000"},
	}

	for _, keep := range [][]string{nil, {"tokenBalances"}, {"balances"}} {
		for _, tc := range testcases {
			poolSim := newVaultPoolSimulatorWithoutBalances(t, keep...)
			result, err := legacyQuote(poolSim, testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: bignumber.NewBig10(tc.amountIn)},
				TokenOut:      dai,
			})
			require.NoError(t, err, keep, tc.tokenIn, tc.amountIn)
			require.Equal(t, tc.amountOut, result.TokenAmountOut.Amount.String(), keep, tc.tokenIn, tc.amountIn)
		}
	}
}

func TestUpdateBalanceWithoutBalanceData(t *testing.T) {
	t.Parallel()

	poolSim := newVaultPoolSimulatorWithoutBalances(t)
	amountIn := bignumber.NewBig10("29366765164639539")
	result, err := legacyQuote(poolSim, testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: cbETH, Amount: amountIn}, TokenOut: dai})
	require.NoError(t, err)

	testutil.LegacySim{IPoolSim: poolSim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: cbETH, Amount: amountIn},
		TokenAmountOut: *result.TokenAmountOut,
		SwapInfo:       result.SwapInfo,
	})

	// as before this change: the full amount is booked, and no balance maps are created
	require.Equal(t, new(big.Int).Add(bignumber.NewBig10("7881748597428798"), amountIn).String(), poolSim.vault.PoolAmounts[cbETH].String())
	require.Empty(t, poolSim.vault.Balances)
	require.Empty(t, poolSim.vault.TokenBalances)
}

func TestCalcAmountOutWhenPoolAmountExceedsTokenBalance(t *testing.T) {
	t.Parallel()

	poolSim := newVaultPoolSimulator(t)
	poolSim.vault.PoolAmounts[cbETH] = uint256.MustFromBig(new(big.Int).Add(poolSim.vault.TokenBalances[cbETH].ToBig(), big.NewInt(1)))

	// on chain the same swap passes when poolAmounts[cbETH] == tokenBalances[cbETH] and reverts with "Vault: invalid increase" one above
	_, err := legacyQuote(poolSim, testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: cbETH, Amount: bignumber.NewBig10("29366592978679957")},
		TokenOut:      dai,
	})
	require.ErrorIs(t, err, ErrVaultInvalidIncrease)
}

func TestCalcAmountOutAtMaxUsdfAmount(t *testing.T) {
	t.Parallel()

	amountIn := bignumber.NewBig10("29366592978679957")
	// usdfAmount the swap adds: the largest usdfAmounts[cbETH] the chain accepts is maxUsdfAmounts[cbETH] minus this
	const usdfAmount = 119656052898444306

	poolSim := newVaultPoolSimulator(t)
	poolSim.vault.MaxUSDFAmounts[cbETH] = uint256.MustFromBig(new(big.Int).Add(poolSim.vault.USDFAmounts[cbETH].ToBig(), big.NewInt(usdfAmount)))

	result, err := legacyQuote(poolSim, testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: cbETH, Amount: amountIn}, TokenOut: dai})
	require.NoError(t, err)
	require.Equal(t, "113830186359026279", result.TokenAmountOut.Amount.String())

	poolSim.vault.MaxUSDFAmounts[cbETH] = uint256.MustFromBig(new(big.Int).Sub(poolSim.vault.MaxUSDFAmounts[cbETH].ToBig(), big.NewInt(1)))

	_, err = legacyQuote(poolSim, testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: cbETH, Amount: amountIn}, TokenOut: dai})
	require.ErrorIs(t, err, ErrVaultMaxUsdfExceeded)
}

func TestUpdateBalanceTracksTokenBalances(t *testing.T) {
	t.Parallel()

	amountIn := bignumber.NewBig10("29366765164639539")
	vault := newVaultPoolSimulator(t)
	result, err := legacyQuote(vault, testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: cbETH, Amount: amountIn}, TokenOut: dai})
	require.NoError(t, err)

	poolSim := vault.CloneState()
	testutil.LegacySim{IPoolSim: poolSim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: cbETH, Amount: amountIn},
		TokenAmountOut: *result.TokenAmountOut,
		SwapInfo:       result.SwapInfo,
	})
	sim := poolSim.(*PoolSimulator).vault

	// _transferIn credits the balance growth over tokenBalances: 29366765164639539 - (29294247215151550 - 4247215151549)
	amountInCredited := bignumber.NewBig10("76765164639538")
	priceIn, err := sim.GetMinPrice(cbETH)
	require.NoError(t, err)
	usdfAmount := new(big.Int).Div(new(big.Int).Mul(amountInCredited, priceIn.ToBig()), PricePrecision.ToBig())

	// real cbETH balance 4247215151549 plus the amount sent
	require.Equal(t, bignumber.NewBig10("29371012379791088").String(), sim.Balances[cbETH].String())
	require.Equal(t, sim.Balances[cbETH], sim.TokenBalances[cbETH])
	require.Equal(t, new(big.Int).Add(bignumber.NewBig10("7881748597428798"), amountInCredited).String(), sim.PoolAmounts[cbETH].String())
	require.Equal(t, new(big.Int).Add(bignumber.NewBig10("586223975547514340410"), usdfAmount).String(), sim.USDFAmounts[cbETH].String())

	require.Equal(t, new(big.Int).Sub(bignumber.NewBig10("228400568498211963"), result.TokenAmountOut.Amount).String(), sim.Balances[dai].String())
	require.Equal(t, sim.Balances[dai], sim.TokenBalances[dai])
	require.Equal(
		t,
		new(big.Int).Sub(bignumber.NewBig10("5086769775920084194335"), new(big.Int).Add(result.TokenAmountOut.Amount, result.Fee.Amount)).String(),
		sim.PoolAmounts[dai].String(),
	)

	// the clone owns its balances
	require.Equal(t, bignumber.NewBig10("4247215151549").String(), vault.vault.Balances[cbETH].String())
	require.Equal(t, bignumber.NewBig10("29294247215151550").String(), vault.vault.TokenBalances[cbETH].String())

	// the cbETH gap is closed, so the credited amount now needs no gap on top; the DAI balance is halved by each swap:
	// one more swap of that size passes, the next pays out more than is left
	amountIn = amountInCredited
	result, err = legacyQuote(poolSim, testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: cbETH, Amount: amountIn}, TokenOut: dai})
	require.NoError(t, err)
	require.Equal(t, "114086083964856773", result.TokenAmountOut.Amount.String())

	testutil.LegacySim{IPoolSim: poolSim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: cbETH, Amount: amountIn},
		TokenAmountOut: *result.TokenAmountOut,
		SwapInfo:       result.SwapInfo,
	})
	_, err = legacyQuote(poolSim, testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: cbETH, Amount: amountIn}, TokenOut: dai})
	require.ErrorIs(t, err, ErrVaultInsufficientTokenBalance)
}

// legacyQuote quotes through the big.Int shape; a native result has no Fee, so it comes from SwapInfo.
func legacyQuote(sim pool.IPoolSim, params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(params)
	if err == nil {
		info := res.SwapInfo.(SwapInfo)
		res.Fee.Amount = info.Fee.ToBig()
	}
	return res, err
}
