package efficientprop

import (
	"bytes"
	"math/big"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

const (
	// complianceFull is the complianceConfig() hook type a swap asks (type 0 is a deposit list, which none does),
	// complianceSwap the mask's bits under which a swap asks it, of its caller and of its recipient, and complianceMask
	// every bit a mask has.
	complianceFull = 1
	complianceSwap = 1<<1 | 1<<2
	complianceMask = 0x3f
	// maxSafetyHooks is how many safety hooks a pool can name.
	maxSafetyHooks = 4
	// pairAssetBit is the pair word's bit of a pair with an asset module, a tokenized stock's.
	pairAssetBit = 15
)

// poolRefuses is whether a listing's pool can refuse a fill its front quotes for who makes it, or is of a version this
// source does not read (Front.reads), from the pool's own answers in the head read (views): poolCodeVersion(),
// complianceConfig() and safetyHooks(), each a call's return data, nil where it reverted. hooks is how many safety hooks
// a pool that refuses no one names.
//
// The front's quote asks the pool its room alone, under each safety hook's cap. The fill also asks the pool's
// compliance hook about its caller and its recipient, whom no quote names, and reverts where it refuses one: a listing
// on a pool whose compliance hook a swap asks is not quoted. A pool's owner can set one at any time, so every refresh
// asks, in its head read. What a safety hook may refuse beyond its cap is the README's (Pools with hooks).
//
// known is false where the refresh cannot tell, an answer missing or not its layout to the byte: the state held then
// stands to its end, and nothing new is quoted.
func (f Front) poolRefuses(views [3][]byte) (refuses, known bool, hooks int) {
	v, ok := exactly(&poolABI, "poolCodeVersion", views[0])
	if !ok {
		return false, false, 0
	}
	if !f.reads(v[0].(uint32)) {
		return true, true, 0
	}
	c, ok := exactly(&poolABI, "complianceConfig", views[1])
	if !ok {
		return false, false, 0
	}
	hook, mask, hookType := c[0].(common.Address), c[1].(uint8), c[2].(uint8)
	if mask > complianceMask || hookType > complianceFull {
		return false, false, 0
	}
	if hook != (common.Address{}) && hookType == complianceFull && mask&complianceSwap != 0 {
		return true, true, 0
	}
	s, ok := exactly(&poolABI, "safetyHooks", views[2])
	if !ok || len(s[0].([]common.Address)) > maxSafetyHooks {
		return false, false, 0
	}
	return false, true, len(s[0].([]common.Address))
}

// limitOver is what each fill of a listing may need over its lenders' gas limit: its pool's safety hooks, run after every
// fill, and a tokenized stock's checks. lenders are the pool's answers of its lenders (headRead.lenderViews).
func limitOver(v DoorView, hooks int, lenders [][]byte) (gas int64) {
	if hooks > 0 {
		gas = hookLimit(lenders) + int64(hooks-1)*gasLimitHookMore
	}
	if v.PairWord != nil && v.PairWord.Bit(pairAssetBit) == 1 {
		gas += gasLimitStock
	}
	return gas
}

// hookLimit is what a pool's first safety hook may need, which may read every lender of the pool, whether the fill uses
// it or not. One that isn't known or can't be read counts as the dearest, and a count that can't be read as one of those.
func hookLimit(lenders [][]byte) int64 {
	if len(lenders) == 0 {
		return gasLimitHook + readGasLimit(lenderVenus)
	}
	count, ok := exactly(&poolABI, "venueCount", lenders[0])
	if !ok {
		return gasLimitHook + readGasLimit(lenderVenus)
	}
	views, gas := lenders[1:], gasLimitHook
	if n := count[0].(*big.Int); n.Cmp(big.NewInt(int64(len(views)))) < 0 {
		views = views[:n.Int64()]
	}
	for _, view := range views {
		kind := uint8(lenderVenus)
		if lender, ok := exactly(&poolABI, "venueInfo", view); ok {
			kind = lender[4].(uint8)
		}
		switch _, as := lenderAs(kind); as {
		case lenderMorphoBlue:
			gas += gasLimitHookMorpho
		case lenderAaveV3:
			gas += gasLimitHookAave
		default:
			gas += readGasLimit(kind)
		}
	}
	return gas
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
