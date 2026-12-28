package oortprop

import (
	"encoding/json"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func TestSequentialAllocations(t *testing.T) {
	s := fundedSnapshot(t)
	for _, tc := range []struct {
		forward                 bool
		r0, r1, out             uint64
		growth, total, protocol string
	}{
		{
			true, 25_000_000_000, 1_994_999_902_605, 5_000_097_395,
			"-500696784690098551367057118",
			"103845932163728705669624412913830740000000000000000",
			"51922964830122391109565828039272575000000000000000",
		},
		{
			false, 20_015_113_207, 1_999_999_902_605, 4_984_886_793,
			"77194607401930264477643335789",
			"103846709116770571873254703017759810000000000000000",
			"51923547544903790762288545617219377500000000000000",
		},
	} {
		c, err := prepareCurve(s)
		require.NoError(t, err)
		before := c
		q, err := c.quoteExactIn(tc.forward, uint256.Int{5_000_000_000})
		require.NoError(t, err)
		require.Equal(t, before, c)
		require.Equal(t, uint256.Int{tc.out}, q.AmountOut)
		require.Equal(t, *int256.NewInt((5_000_000_000 - int64(tc.out)) * 100_000_000), q.FeeValue)
		s = q.Next
		require.Equal(t, uint256.Int{tc.r0}, s.Reserve0)
		require.Equal(t, uint256.Int{tc.r1}, s.Reserve1)
		require.Equal(t, *int256.MustFromDec(tc.growth), s.Fees.FeeGrowth)
		require.Equal(t, *uint256.MustFromDecimal(tc.total), s.Fees.TotalUnits)
		require.Equal(t, *uint256.MustFromDecimal(tc.protocol), s.Fees.ProtocolUnits)
		lp, err := positionUnits(s.Fees.TotalShares, 2500, s.Fees.FeeGrowth, int256.Int{})
		require.NoError(t, err)
		require.Equal(t, s.Fees.TotalUnits, *lp.Add(&lp, &s.Fees.ProtocolUnits))
	}
}

func TestFeeLimits(t *testing.T) {
	s := protocolSnapshot()
	s.Fees.TotalUnits, s.Fees.ProtocolUnits = *big256.UMax, *big256.UMax
	c, err := prepareCurve(s)
	require.NoError(t, err)
	_, err = c.quoteExactIn(false, uint256.Int{1_000_000})
	require.Error(t, err)
	s = fundedSnapshot(t)
	s.Fees.HighestFloor = s.Fees.FeeGrowth
	c, err = prepareCurve(s)
	require.NoError(t, err)
	_, err = c.quoteExactIn(true, uint256.Int{5_000_000_000})
	require.Error(t, err)

	// A negative fee still requires collateral even when it rounds to zero ticks.
	s = fundedSnapshot(t)
	s.Fees.ProtocolUnits.Clear()
	_, err = s.Fees.allocate(*int256.NewInt(-1), *big256.UMax)
	require.Error(t, err)
	s.Fees.ProtocolUnits.SetOne()
	_, err = s.Fees.allocate(*int256.NewInt(-1), *big256.UMax)
	require.NoError(t, err)
}

func TestLPBounds(t *testing.T) {
	zero := int256.Int{}
	floor, ok, err := rebateFloor(zero, 10000)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, *int256.MustFromDec("-5192296858534827628530496329220095"), floor)
	units, err := positionUnits(uint256.Int{2}, 10000, floor, zero)
	require.NoError(t, err)
	require.Equal(t, uint256.Int{20000}, units)
	_, ok, err = rebateFloor(zero, 0)
	require.NoError(t, err)
	require.False(t, ok)
	_, _, err = rebateFloor(zero, 10001)
	require.Error(t, err)
	_, _, err = rebateFloor(int256.Int{0, 0, 0, 1 << 63}, 1)
	require.Error(t, err)
	_, err = positionUnits(*big256.UMax, 1, zero, zero)
	require.Error(t, err)
	_, err = positionUnits(*big256.U1, 10001, zero, zero)
	require.Error(t, err)
}

func TestAllocationSign(t *testing.T) {
	f := protocolSnapshot().Fees
	a := Allocation{FeeValue: *int256.NewInt(-1), ProtocolUnitsDelta: uint256.Int{10}}
	next, err := f.applyAllocation(a)
	require.NoError(t, err)
	require.Equal(t, *new(uint256.Int).SubUint64(&f.TotalUnits, 10), next.TotalUnits)
	require.Equal(t, next.TotalUnits, next.ProtocolUnits)
	a.GrowthDelta.SetOne()
	_, err = f.applyAllocation(a)
	require.Error(t, err)
}

func TestFeeStateJSON(t *testing.T) {
	f := fundedSnapshot(t).Fees
	data, err := json.Marshal(f)
	require.NoError(t, err)
	var restored FeeState
	require.NoError(t, json.Unmarshal(data, &restored))
	require.Equal(t, f, restored)
}

func TestRebateExhaustsCollateral(t *testing.T) {
	s := fundedSnapshot(t)
	// Only one rebate at the quoted size fits above this position's floor.
	s.Fees.HighestFloor = *int256.MustFromDec("-500696784690098551367057118")
	c, err := prepareCurve(s)
	require.NoError(t, err)
	q, err := c.quoteExactIn(true, uint256.Int{5_000_000_000})
	require.NoError(t, err)
	next, err := prepareCurve(q.Next)
	require.NoError(t, err)
	_, err = next.quoteExactIn(true, uint256.Int{5_000_000_000})
	require.ErrorIs(t, err, errInsufficientRebate)
	_, err = c.quoteExactIn(true, uint256.Int{5_000_000_000})
	require.NoError(t, err)
}
