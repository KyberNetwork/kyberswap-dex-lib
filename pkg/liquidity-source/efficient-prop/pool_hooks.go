package efficientprop

import (
	"bytes"
	"slices"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

const (
	// poolVersionHooks is the poolCodeVersion() of the pools whose own hooks this source reads (a front's config may
	// name later ones beside it, Front.PoolCodeVersions), and poolVersionNoHooks the last of the versions before it, 1
	// to 3, whose pools have no such hook and neither view of one.
	poolVersionHooks   uint32 = 5
	poolVersionNoHooks uint32 = 3

	// complianceFull is the complianceConfig() hook type a swap asks (type 0 is a deposit list, which none does),
	// complianceSwap the mask's bits under which a swap asks it, of its caller and of its recipient, and complianceMask
	// every bit a mask has.
	complianceFull = 1
	complianceSwap = 1<<1 | 1<<2
	complianceMask = 0x3f
)

// poolHooks is whether a listing's pool can refuse a fill its front quotes, from the pool's own answers in the head
// read (views): poolCodeVersion(), complianceConfig() and safetyHooks(), each a call's return data, nil where it
// reverted.
//
// The front's quote asks the pool its room alone, under each safety hook's cap. The fill also asks the pool's
// compliance hook about its caller and its recipient, and each safety hook about the fill made, and reverts where one
// refuses. So a listing is quoted only on a pool of version 1 to 3, which has no such hook, or on one of version 5, or
// another the front names (versions), that names no safety hook the front has not approved and no compliance hook a
// swap asks. A pool's owner can set a hook at any time, so every refresh asks, in its head read.
//
// hookGas is the gas the pool's approved safety hooks add to a fill (Front.hookGas). hooked is a pool with a hook that
// is not approved, or of a version this source does not read: its listing is not quoted, for a reason no new block
// lifts. known is false where the refresh cannot tell, an answer missing or not its layout to the byte: the listing is
// not quoted for that refresh.
func (f Front) poolHooks(views [3][]byte) (hookGas int64, hooked, known bool) {
	v, ok := exactly(&poolABI, "poolCodeVersion", views[0])
	if !ok {
		return 0, false, false
	}
	switch ver := v[0].(uint32); {
	case ver >= 1 && ver <= poolVersionNoHooks:
		return 0, false, true
	case !slices.Contains(f.versions(), ver):
		return 0, true, true
	}
	c, okC := exactly(&poolABI, "complianceConfig", views[1])
	s, okS := exactly(&poolABI, "safetyHooks", views[2])
	if !okC || !okS {
		return 0, false, false
	}
	hook, mask, hookType := c[0].(common.Address), c[1].(uint8), c[2].(uint8)
	if mask > complianceMask || hookType > complianceFull {
		return 0, false, false
	}
	screens := hook != (common.Address{}) && hookType == complianceFull && mask&complianceSwap != 0
	hookGas, approved := f.hookGas(s[0].([]common.Address))
	return hookGas, screens || !approved, true
}

// exactly is ret, a call's return data, read as method's outputs, where ret is their encoding to the byte. go-ethereum
// reads an answer longer than its layout, and an address with bits above its 160, with no error, so the values read
// are packed again and held to ret. False where the call reverted (nil) or answered anything else.
func exactly(a *abi.ABI, method string, ret []byte) ([]any, bool) {
	outputs := a.Methods[method].Outputs
	vals, err := outputs.Unpack(ret)
	if err != nil {
		return nil, false
	}
	packed, err := outputs.Pack(vals...)
	return vals, err == nil && bytes.Equal(packed, ret)
}
