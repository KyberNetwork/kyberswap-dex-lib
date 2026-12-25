package oortprop

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// oort-math c652e23 tests/reference.rs. Keep the 15-column format so the
// same helper can also check the extended Solidity reference cases locally.
func checkQuoteRows(t *testing.T, path string) {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer func() { require.NoError(t, file.Close()) }()
	rows := bufio.NewScanner(file)
	count := 0
	for rows.Scan() {
		row := strings.Fields(rows.Text())
		require.Len(t, row, 15)
		var s Snapshot
		var forward, exactIn, reject uint8
		p := &s.Parameters
		_, err = fmt.Sscan(strings.Join(row[2:12], " "), &s.Oracle.PriceE6, &s.Decimals0, &s.Decimals1,
			&p.LinearCoefficientX60, &p.Lambda1X58, &p.AlphaX60, &p.Lambda2X58, &s.Oracle.SpreadPPM, &forward, &exactIn)
		require.NoError(t, err)
		_, err = fmt.Sscan(row[14], &reject)
		require.NoError(t, err)
		s.Reserve0 = *uint256.MustFromDecimal(row[0])
		s.Reserve1 = *uint256.MustFromDecimal(row[1])
		s.Fees = FeeState{TotalUnits: *big256.U2Pow128, ProtocolUnits: *big256.U2Pow128}
		c, err := prepareCurve(s)
		require.NoError(t, err, rows.Text())
		want := *uint256.MustFromDecimal(row[13])
		if reject == 1 {
			want.Clear()
		}
		checkQuote(t, &c, forward == 1, exactIn == 1, *uint256.MustFromDecimal(row[12]), want, rows.Text())
		count++
	}
	require.NoError(t, rows.Err())
	require.Positive(t, count)
	t.Logf("%d reference rows matched", count)
}

func checkQuote(t *testing.T, c *curve, forward, exactIn bool, amount, want uint256.Int, line string) {
	t.Helper()
	quote := c.quoteExactOut
	if exactIn {
		quote = c.quoteExactIn
	}
	q, err := quote(forward, amount)
	if want.IsZero() {
		require.Error(t, err, line)
		return
	}
	require.NoError(t, err, line)
	paid, sent := amount, want
	if !exactIn {
		paid, sent = sent, paid
	}
	require.Equal(t, paid, q.AmountIn, line)
	require.Equal(t, sent, q.AmountOut, line)
}

func TestRoundingAndCapacity(t *testing.T) {
	checkQuoteRows(t, "testdata/boundaries.txt")
}

// Fixtures from oort-math tests/pool.rs and the PairPool public quotes in pool.txt.
func protocolSnapshot() Snapshot {
	units := new(uint256.Int).Mul(&unitsPerShare, uint256.NewInt(1_000_000_000_000))
	return Snapshot{
		Reserve0: uint256.Int{10_000_000_000}, Reserve1: uint256.Int{1_000_000_000_000},
		Decimals0: 8, Decimals1: 6, Oracle: OracleQuote{PriceE6: 100_000_000},
		Parameters: CurveParameters{1153036796757307661, 1865698342704992774, 946021388242982, 1865698342704992774},
		Fees:       FeeState{TotalUnits: *units, ProtocolUnits: *units},
	}
}

func fundedSnapshot(t *testing.T) Snapshot {
	s := protocolSnapshot()
	s.Parameters = CurveParameters{1152944563036939113, 3249580082870103034, 299283887213825, 637619197868744831}
	s.Reserve0.Mul(&s.Reserve0, big256.U2)
	s.Reserve1.Mul(&s.Reserve1, big256.U2)
	s.Fees.TotalShares = uint256.Int{1_000_000_000_000}
	s.Fees.ProtocolWeight = uint256.Int{7_500_000_000_000_000}
	s.Fees.TotalUnits.Mul(&s.Fees.TotalUnits, big256.U2)
	var err error
	s.Fees.HighestFloor, s.Fees.HasFloor, err = rebateFloor(int256.Int{}, 2500)
	require.NoError(t, err)
	return s
}

func TestPublicPoolQuotes(t *testing.T) {
	data, err := os.ReadFile("testdata/pool.txt")
	require.NoError(t, err)
	compare := func(name string, s Snapshot) {
		c, err := prepareCurve(s)
		require.NoError(t, err)
		count := 0
		for line := range strings.Lines(string(data)) {
			row := strings.Fields(line)
			if row[0] != name {
				continue
			}
			require.Len(t, row, 6)
			amount := *uint256.MustFromDecimal(row[1])
			for i, val := range row[2:] {
				checkQuote(t, &c, i < 2, i%2 == 0, amount, *uint256.MustFromDecimal(val), line)
			}
			count++
		}
		require.Equal(t, 8, count, name)
	}
	funded := fundedSnapshot(t)
	empty := funded
	empty.Reserve0, empty.Reserve1, empty.Fees = uint256.Int{}, uint256.Int{}, FeeState{}
	compare("empty", empty)
	s := protocolSnapshot()
	compare("protocol", s)
	s.Parameters = funded.Parameters
	s.Fees = funded.Fees
	s.Fees.TotalUnits = s.Fees.ProtocolUnits
	s.Fees.ProtocolUnits.Clear()
	compare("unfunded", s)
	compare("funded", funded)
	c, err := prepareCurve(funded)
	require.NoError(t, err)
	q, err := c.quoteExactIn(true, uint256.Int{5_000_000_000})
	require.NoError(t, err)
	s = q.Next
	compare("afterSwap", s)
	s.Oracle.SpreadPPM = 321
	compare("spread", s)
	s.Oracle.SpreadPPM = 10000
	compare("cap", s)
	s.Oracle.SpreadPPM = 10001
	compare("overCap", s)
	s.Oracle.SpreadPPM = 0
	s.Pauses.ZeroForOne = true
	compare("stopped", s)
	s.Pauses.Paused = true
	compare("paused", s)

	s = protocolSnapshot()
	s.Reserve0.AddUint64(&s.Reserve0, 10000)
	s.Reserve1.AddUint64(&s.Reserve1, 1_000_000)
	s.Fees.TotalShares = uint256.Int{1_000_000}
	s.Fees.HighestFloor, s.Fees.HasFloor, err = rebateFloor(int256.Int{}, 10000)
	require.NoError(t, err)
	s.Fees.TotalUnits.Add(&s.Fees.TotalUnits, new(uint256.Int).Mul(&unitsPerShare, &s.Fees.TotalShares))
	compare("lpFloor", s)
}

func TestSnapshotValidation(t *testing.T) {
	for _, invalid := range []func(*Snapshot){
		func(s *Snapshot) { s.Decimals1 = 19 },
		func(s *Snapshot) { s.Reserve0 = *big256.U2Pow112 },
		func(s *Snapshot) { s.Oracle.PriceE6 = 1 << 40 },
		func(s *Snapshot) { s.Parameters.Lambda1X58 = 0 },
		func(s *Snapshot) { s.Parameters.LinearCoefficientX60 = 1 << 60; s.Parameters.AlphaX60 = 0 },
		func(s *Snapshot) { s.Fees = FeeState{} },
		func(s *Snapshot) { s.Fees.ProtocolUnits = *big256.UMax },
		func(s *Snapshot) { s.Fees.TotalShares = *big256.UMax },
		func(s *Snapshot) { s.Fees.HasFloor = false },
		func(s *Snapshot) { s.Fees.HighestFloor = *int256.NewInt(1) },
	} {
		s := fundedSnapshot(t)
		invalid(&s)
		_, err := prepareCurve(s)
		require.Error(t, err)
	}
	s := protocolSnapshot()
	s.Oracle.PriceE6 = 0
	c, err := prepareCurve(s)
	require.NoError(t, err)
	_, err = c.quoteExactOut(true, uint256.Int{1000})
	require.Error(t, err)
}

func TestSnapshotJSON(t *testing.T) {
	s := fundedSnapshot(t)
	s.Fees.FeeGrowth = *int256.NewInt(-1)
	data, err := json.Marshal(s)
	require.NoError(t, err)
	var restored Snapshot
	require.NoError(t, json.Unmarshal(data, &restored))
	require.Equal(t, s, restored)
}

func TestExactOutMinimumInput(t *testing.T) {
	c, err := prepareCurve(fundedSnapshot(t))
	require.NoError(t, err)
	target := uint256.Int{5_000_000_000}
	for _, forward := range []bool{false, true} {
		q, err := c.quoteExactOut(forward, target)
		require.NoError(t, err)
		covered, err := c.quoteExactIn(forward, q.AmountIn)
		require.NoError(t, err)
		require.False(t, covered.AmountOut.Lt(&target))
		below, err := c.quoteExactIn(forward, sub(q.AmountIn, *big256.U1))
		require.NoError(t, err)
		require.True(t, below.AmountOut.Lt(&target))
		_, err = c.quoteExactIn(forward, *big256.U2Pow112)
		require.Error(t, err)
		_, err = c.quoteExactOut(forward, *big256.U2Pow112)
		require.Error(t, err)
	}
}

func TestSignedShiftAndWideComparison(t *testing.T) {
	// Floor(-1 / 2^124) = -1.
	require.Equal(t, *big256.UMax, mulQ124(*big256.UMax, *big256.U1))

	// (2^768 - 1) * (2^256 - 1) exercises all 16 limbs and carry chains.
	l := level{den: *big256.UMax}
	for i := range l.num {
		l.num[i] = ^uint64(0)
	}
	var product, want [16]uint64
	want[0] = 1
	for i := 4; i < len(want); i++ {
		want[i] = ^uint64(0)
	}
	want[12]--
	mulWide(product[:], l.num[:], &l.den)
	require.Equal(t, want, product)
	require.True(t, l.atLeast(&l))
	smaller := l
	smaller.num[0]--
	require.True(t, l.atLeast(&smaller))
	require.False(t, smaller.atLeast(&l))
}
