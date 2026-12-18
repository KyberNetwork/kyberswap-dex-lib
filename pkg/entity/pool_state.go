package entity

import "slices"

// StateEqual reports whether a and b hold the same pool state: every field a pool simulator is built from.
//
// Address, ReserveUsd, AmplifiedTvl, Timestamp and BlockNumber are metadata and are not compared: a refresh that
// changes only them leaves the simulator's quotes unchanged (a staleness-gated source sees a newer Timestamp through
// its consumer's heartbeat, not through this). TestPoolFieldsClassified fails when a field is added to Pool without
// being classified here, so a new field cannot be skipped by accident.
//
// It is named StateEqual, not Equal, on purpose: an Equal method would be picked up by go-cmp and silently make
// cmp.Equal/cmp.Diff ignore the metadata fields.
func (a *Pool) StateEqual(b *Pool) bool {
	if a == b {
		return true // the same pool, or both nil
	}
	if a == nil || b == nil {
		return false
	}
	return a.Exchange == b.Exchange &&
		a.Type == b.Type &&
		a.SwapFee == b.SwapFee &&
		a.Extra == b.Extra &&
		a.StaticExtra == b.StaticExtra &&
		a.TotalSupply == b.TotalSupply &&
		slices.Equal(a.Reserves, b.Reserves) &&
		slices.EqualFunc(a.Tokens, b.Tokens, func(x, y *PoolToken) bool {
			if x == y {
				return true
			}
			if x == nil || y == nil {
				return false
			}
			return *x == *y
		})
}
