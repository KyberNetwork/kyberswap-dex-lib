package quartzbackstop

import (
	"math/rand/v2"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// curveVectors are BackstopCurve.withinCap and BackstopCurve.discount of the deployed source
// (src/lib/BackstopCurve.sol, solc 0.8.28), run with forge: pendingFace, face, referenceAssets,
// withinCap, discount. They cover one segment, both segments, the kink and the cap.
var curveVectors = []struct {
	pendingFace, face, t string
	within               bool
	discount             string
}{
	{"0", "100000000000000000000", "1000000000000000000000000", true, "350043333333333334"},
	{"0", "1", "1000000000000000000000000", true, "2"},
	{"0", "500000000000000000000000", "1000000000000000000000000", true, "2833333333333333333334"},
	{"0", "900000000000000000000000", "1000000000000000000000000", true, "8062500000000000000000"},
	{"0", "900000000000000000000001", "1000000000000000000000000", false, "0"},
	{"700000000000000000000000", "100000000000000000000000", "1000000000000000000000000", true, "1155833333333333333334"},
	{"750000000000000000000000", "50000000000000000000000", "1000000000000000000000000", true, "666666666666666666667"},
	{"800000000000000000000000", "50000000000000000012345", "1000000000000000000000000", true, "1000000000000000000289"},
	{"333333333333333333333333", "142857142857142857143856", "1000000000000000000000000", true, "1001133786848072562367"},
	{"740000000000000000000000", "20000000000000000000001", "1000000000000000000000000", true, "206233333333333333335"},
	{"890000000000000000000000", "10000000000000000000000", "1000000000000000000000000", true, "293333333333333333334"},
	{"0", "100000000000000000000", "123456789000000000000000007", true, "350000351000003195"},
	{"0", "1", "123456789000000000000000007", true, "2"},
	{"0", "61728394500000000000000003", "123456789000000000000000007", true, "349794235500000000000002"},
	{"0", "111111110100000000000000006", "123456789000000000000000007", true, "995370361312500000000004"},
	{"0", "111111110100000000000000007", "123456789000000000000000007", false, "0"},
	{"86419752300000000000000004", "12345678900000000000000000", "123456789000000000000000007", true, "142695471952500000000002"},
	{"92592591750000000000000005", "6172839450000000000000000", "123456789000000000000000007", true, "82304526000000000000002"},
	{"98765431200000000000000005", "6172839450000000000012345", "123456789000000000000000007", true, "123456789000000000000289"},
	{"41152263000000000000000002", "17636684142857142857143857", "123456789000000000000000007", true, "123596762683673469387764"},
	{"91358023860000000000000005", "2469135780000000000000001", "123456789000000000000000007", true, "25460905118100000000004"},
	{"109876542210000000000000006", "1234567890000000000000000", "123456789000000000000000007", true, "36213991440000000000000"},
	{"0", "100000000000000000000", "100000000000000000003", false, "0"},
	{"0", "1", "100000000000000000003", true, "2"},
	{"0", "50000000000000000001", "100000000000000000003", true, "283333333333333335"},
	{"0", "90000000000000000002", "100000000000000000003", true, "806250000000000002"},
	{"0", "90000000000000000003", "100000000000000000003", false, "0"},
	{"70000000000000000002", "10000000000000000000", "100000000000000000003", true, "115583333333333335"},
	{"75000000000000000002", "5000000000000000000", "100000000000000000003", true, "66666666666666669"},
	{"80000000000000000002", "5000000000000012345", "100000000000000000003", true, "100000000000000289"},
	{"33333333333333333334", "14285714285714286713", "100000000000000000003", true, "100113378684807265"},
	{"74000000000000000002", "2000000000000000001", "100000000000000000003", true, "20623333333333336"},
	{"89000000000000000002", "1000000000000000000", "100000000000000000003", true, "29333333333333334"},
	{"0", "100000000000000000000", "987654321987654321", false, "0"},
	{"0", "1", "987654321987654321", true, "2"},
	{"0", "493827160993827160", "987654321987654321", true, "2798353912298355"},
	{"0", "888888889788888888", "987654321987654321", true, "7962962971025465"},
	{"0", "888888889788888889", "987654321987654321", false, "0"},
	{"691358025391358024", "98765432198765432", "987654321987654321", true, "1141563787164067"},
	{"740740741490740740", "49382716099382716", "987654321987654321", true, "658436214658440"},
	{"790123457590123456", "49382716099395061", "987654321987654321", true, "987654321987943"},
	{"329218107329218107", "141093474569665902", "987654321987654321", true, "988774111468374"},
	{"730864198270864197", "19753086439753087", "987654321987654321", true, "203687243004589"},
	{"879012346569012345", "9876543219876543", "987654321987654321", true, "289711934449713"},
}

func TestDiscountMatchesBackstopCurve(t *testing.T) {
	t.Parallel()
	for _, v := range curveVectors {
		p, f, ref := big256.New(v.pendingFace), big256.New(v.face), big256.New(v.t)
		within, err := withinCap(p, f, ref)
		require.NoError(t, err)
		require.Equal(t, v.within, within, "withinCap(%s, %s, %s)", v.pendingFace, v.face, v.t)
		if !within {
			continue
		}
		d, err := discount(p, f, ref)
		require.NoError(t, err)
		require.Equal(t, v.discount, d.Dec(), "discount(%s, %s, %s)", v.pendingFace, v.face, v.t)
	}
}

// Splitting a sale never lowers the total discount (each term is rounded up on its own).
func TestDiscountSplitNeverCheaper(t *testing.T) {
	t.Parallel()
	ref := big256.New("1000000000000000000000000")
	rng := rand.New(rand.NewPCG(1, 2))
	for range 2_000 {
		total := uint256.NewInt(rng.Uint64() % 9e17)
		total.Mul(total, uint256.NewInt(1e6))
		first := new(uint256.Int).Mod(total, uint256.NewInt(rng.Uint64()%total.Uint64()+1))
		second := new(uint256.Int).Sub(total, first)
		whole, err := discount(big256.U0, total, ref)
		require.NoError(t, err)
		a, err := discount(big256.U0, first, ref)
		require.NoError(t, err)
		b, err := discount(first, second, ref)
		require.NoError(t, err)
		require.False(t, new(uint256.Int).Add(&a, &b).Lt(&whole), "split %s + %s", first, second)
	}
}

// Overflows the contract reverts on are errors, not wrapped results.
func TestCurveOverflow(t *testing.T) {
	t.Parallel()
	_, err := withinCap(big256.UMax, big256.U1, big256.U1)
	require.ErrorIs(t, err, ErrOverflow)
	_, err = withinCap(big256.U0, big256.U1, big256.UMax)
	require.ErrorIs(t, err, ErrOverflow)
	_, err = discount(big256.U0, big256.U1, big256.UMax)
	require.ErrorIs(t, err, ErrOverflow)
}

// shareFace is the source's floor conversion, and sharesForFace its exact inverse: the fewest
// shares whose face reaches a target.
func TestShareFaceAndInverse(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(3, 4))
	for _, kind := range []uint8{kindCooldown, kindAxis} {
		for range 2_000 {
			assets := new(uint256.Int).Mul(uint256.NewInt(rng.Uint64()), uint256.NewInt(rng.Uint64()%1e9+1))
			supply := new(uint256.Int).Mul(uint256.NewInt(rng.Uint64()), uint256.NewInt(rng.Uint64()%1e9+1))
			shares := new(uint256.Int).Mul(uint256.NewInt(rng.Uint64()), uint256.NewInt(rng.Uint64()%1e6+1))

			face, ok := shareFace(kind, shares, assets, supply)
			require.True(t, ok)
			// shares < 2^84 and assets < 2^94: the plain product fits, so this needs no mulDiv
			num, den := new(uint256.Int).Set(assets), new(uint256.Int).Set(supply)
			if kind == kindCooldown {
				num.AddUint64(num, 1)
				den.AddUint64(den, 1)
			}
			want := new(uint256.Int).Mul(shares, num)
			want.Div(want, den)
			require.Equal(t, want.Dec(), face.Dec())

			if face.IsZero() {
				continue
			}
			least, ok := sharesForFace(kind, &face, assets, supply)
			require.True(t, ok)
			got, _ := shareFace(kind, &least, assets, supply)
			require.False(t, got.Lt(&face))
			if !least.IsZero() {
				below, _ := shareFace(kind, new(uint256.Int).SubUint64(&least, 1), assets, supply)
				require.True(t, below.Lt(&face))
			}
		}
	}

	// Axis: an empty vault converts one to one; a vault with supply and no assets converts to 0.
	face, ok := shareFace(kindAxis, uint256.NewInt(7), big256.U0, big256.U0)
	require.True(t, ok)
	require.Equal(t, uint64(7), face.Uint64())
	face, ok = shareFace(kindAxis, uint256.NewInt(7), big256.U0, big256.U1)
	require.True(t, ok)
	require.True(t, face.IsZero())
	_, ok = sharesForFace(kindAxis, big256.U1, big256.U0, big256.U1)
	require.False(t, ok)

	// A conversion that overflows reverts in the source.
	_, ok = shareFace(kindCooldown, big256.UMax, big256.UMax, big256.U1)
	require.False(t, ok)
	_, ok = shareFace(kindCooldown, big256.UMax, uint256.NewInt(2), big256.U0)
	require.False(t, ok)
}
