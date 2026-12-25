package twocryptong

import (
	"github.com/KyberNetwork/ethrpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
)

// VersionV3 is Yield Basis twocrypto v3.0.0.
const VersionV3 = "v3.0.0"

// V3RPC receives v3.0.0's profit and fee-split views and, for a known policy, the policy's state and immutables.
type V3RPC struct {
	LpXcpProfit, ReservedProfitFraction, AdminFee *uint256.Int

	policyQueried string
	State         struct {
		LastUpdateTs, LastPrices, FastEma, SlowEma, PriceScale *uint256.Int
	}
	FastHalfLife, SlowHalfLife, Kappa, Deadband, MinCap, MaxCap *uint256.Int
}

// PreviousPolicy is the policy a stored pool state recorded, or "".
func PreviousPolicy(extra string) string {
	var e struct{ PolicyAddress string }
	if json.Unmarshal([]byte(extra), &e) != nil {
		return ""
	}
	return e.PolicyAddress
}

// AddV3Calls adds the reads of lp_xcp_profit, reserved_profit_fraction and admin_fee and, when previousPolicy
// is a YBTwocryptoPolicy (nativeFeePolicies), of its state and immutables. The policy is the one the pool had at
// the previous refresh: it is read in the same multicall, and Apply keeps its state only if the pool still
// points to it.
func AddV3Calls(add func(*ethrpc.Call, []any), poolAddress, previousPolicy string, r *V3RPC) {
	for _, c := range []struct {
		method string
		out    any
	}{
		{poolMethodLpXcpProfit, &r.LpXcpProfit},
		{poolMethodReservedProfitFraction, &r.ReservedProfitFraction},
		{poolMethodAdminFee, &r.AdminFee},
	} {
		add(&ethrpc.Call{ABI: CurveTwocryptoNGABI, Target: poolAddress, Method: c.method}, []any{c.out})
	}
	if !isNativeFeePolicy(previousPolicy) {
		return
	}
	r.policyQueried = previousPolicy
	for _, c := range []struct {
		method string
		out    any
	}{
		{policyMethodFastHalfLife, &r.FastHalfLife},
		{policyMethodSlowHalfLife, &r.SlowHalfLife},
		{policyMethodKappa, &r.Kappa},
		{policyMethodDeadband, &r.Deadband},
		{policyMethodMinCap, &r.MinCap},
		{policyMethodMaxCap, &r.MaxCap},
	} {
		add(&ethrpc.Call{ABI: YBTwocryptoPolicyABI, Target: previousPolicy, Method: c.method}, []any{c.out})
	}
	// state() is a static tuple of five words; the ABI lists them as five named outputs, unpacked by name.
	add(&ethrpc.Call{ABI: YBTwocryptoPolicyABI, Target: previousPolicy, Method: policyMethodState}, []any{&r.State})
}

// Apply stores the reads in extra, after Version and Policy are set: the v3.0.0 fields and the step range
// [adjustment_step_min, adjustment_step_max] from packed_rebalancing_params, and the policy state when complete
// and still the pool's policy.
func (r *V3RPC) Apply(extra *Extra, rebalancingParams *uint256.Int) {
	if extra.Version != VersionV3 {
		return
	}
	if r.LpXcpProfit != nil && r.ReservedProfitFraction != nil && r.AdminFee != nil {
		extra.LpXcpProfit = r.LpXcpProfit
		extra.ReservedProfitFraction = r.ReservedProfitFraction
		extra.AdminFee = r.AdminFee
	}
	if rebalancingParams != nil {
		extra.AdjustmentStepMin = new(uint256.Int).Rsh(rebalancingParams, 128)
		extra.AdjustmentStepMax = new(uint256.Int).Rsh(rebalancingParams, 64)
		extra.AdjustmentStepMax.And(extra.AdjustmentStepMax, uint256.NewInt(^uint64(0)))
	}
	s := &r.State
	if r.policyQueried == "" || r.policyQueried != extra.PolicyAddress || s.LastUpdateTs == nil || s.LastPrices == nil ||
		s.FastEma == nil || s.SlowEma == nil || s.PriceScale == nil || r.FastHalfLife == nil ||
		r.SlowHalfLife == nil || r.Kappa == nil || r.Deadband == nil || r.MinCap == nil || r.MaxCap == nil {
		return
	}
	extra.TwocryptoPolicy = &TwocryptoPolicyState{
		LastUpdateTs: int64(s.LastUpdateTs.Uint64()),
		LastPrices:   s.LastPrices,
		FastEma:      s.FastEma,
		SlowEma:      s.SlowEma,
		PriceScale:   s.PriceScale,
		FastHalfLife: r.FastHalfLife,
		SlowHalfLife: r.SlowHalfLife,
		Kappa:        r.Kappa,
		Deadband:     r.Deadband,
		MinCap:       r.MinCap,
		MaxCap:       r.MaxCap,
	}
}
