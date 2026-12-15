package lunarbasev2

import (
	"encoding/binary"
	"math/big"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// All lanes share cash. Its balance, treasury, partner liabilities, cumulative
// partner fees and fractional remainder must change together. A scalar reserve
// alone cannot model the APR lock or the next partner fee. Encode just these
// mutable fields as one inventory value so a rejected UpdateLimit is atomic.
// big.Int is only the transport type required by pool.SwapLimit.
const cashBytes = 32 + 16 + 16 + 16 + 4

func (s *Snapshot) cashState() *big.Int {
	var buf [cashBytes]byte
	balance := s.Cash.Balance.Bytes32()
	treasury := s.Cash.TreasuryFees.Bytes32()
	partner := s.Cash.PartnerFees.Bytes32()
	cumulative := s.CashPartner.CumulativeFees.Bytes32()
	copy(buf[:32], balance[:])
	copy(buf[32:48], treasury[16:])
	copy(buf[48:64], partner[16:])
	copy(buf[64:80], cumulative[16:])
	binary.BigEndian.PutUint32(buf[80:], s.CashPartner.Remainder)
	return new(big.Int).SetBytes(buf[:])
}

func (s *Snapshot) loadCashState(v *big.Int) bool {
	if v == nil || v.Sign() < 0 || v.BitLen() > cashBytes*8 {
		return false
	}
	var buf [cashBytes]byte
	v.FillBytes(buf[:])
	s.Cash.Balance.SetBytes32(buf[:32])
	s.Cash.TreasuryFees.SetBytes16(buf[32:48])
	s.Cash.PartnerFees.SetBytes16(buf[48:64])
	s.CashPartner.CumulativeFees.SetBytes16(buf[64:80])
	s.CashPartner.Remainder = binary.BigEndian.Uint32(buf[80:])
	return true
}

// With min-merge, min(identity) and min(^identity) can both match a
// simulator only if every lane used the same canonical head and fee context.
func (s *PoolSimulator) inventoryBounds() (id, inverse uint256.Int) {
	id.SetBytes32(crypto.Keccak256([]byte(s.Extra.BlockHash), []byte(s.Extra.Router), []byte(s.Extra.Origin)))
	inverse.Not(&id)
	return id, inverse
}

func (s *PoolSimulator) CalculateLimit() map[string]*big.Int {
	k := s.StaticExtra.Core
	id, inverse := s.inventoryBounds()
	return map[string]*big.Int{
		k: s.Extra.Snapshot.cashState(), k + ":min": id.ToBig(), k + ":max": inverse.ToBig(),
	}
}

func (s *PoolSimulator) GetLimitMergePolicy(string) pool.SwapLimitMergePolicy {
	return pool.SwapLimitMergeMin
}

func (s *PoolSimulator) withInventory(l pool.SwapLimit) (Snapshot, bool) {
	state := s.Extra.Snapshot
	if l == nil {
		return state, true
	}
	k := s.StaticExtra.Core
	id, inverse := s.inventoryBounds()
	match := func(key string, expected uint256.Int) bool {
		got := l.GetLimit(k + key)
		var v uint256.Int
		return got != nil && got.Sign() >= 0 && !v.SetFromBig(got) && v == expected
	}
	if !match(":min", id) || !match(":max", inverse) || !state.loadCashState(l.GetLimit(k)) {
		return Snapshot{}, false
	}
	return state, true
}

func (s *PoolSimulator) updateInventory(l pool.SwapLimit, info *SwapInfo) bool {
	if l == nil {
		return true
	}
	k := s.StaticExtra.Core
	// swaplimit.Inventory debits then credits under the same lock, including
	// when both keys are identical. Replace the whole record in one operation.
	_, _, err := l.UpdateLimit(k, k, info.before.cashState(), info.fill.Next.cashState())
	return err == nil
}
