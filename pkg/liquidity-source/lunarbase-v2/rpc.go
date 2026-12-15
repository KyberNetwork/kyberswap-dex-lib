package lunarbasev2

import (
	"context"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type head struct {
	Hash      common.Hash    `json:"hash"`
	Number    hexutil.Uint64 `json:"number"`
	Timestamp hexutil.Uint64 `json:"timestamp"`
}

func getHead(ctx context.Context, client *rpc.Client, tag string) (head, error) {
	var h head
	err := client.CallContext(ctx, &h, "eth_getBlockByNumber", tag, false)
	if err == nil && (h.Hash == (common.Hash{}) || h.Number == 0 || h.Timestamp == 0) {
		err = errInvalidPool
	}
	return h, err
}

type batch struct {
	core  string
	block rpc.BlockNumberOrHash
	calls []rpc.BatchElem
}

func (b *batch) add(method string, args ...any) *string {
	var result string
	b.calls = append(b.calls, rpc.BatchElem{Method: method, Args: append(args, b.block), Result: &result})
	return &result
}

// All trailing arguments to the views used here are addresses. Results
// consist only of static 32-byte words. Check their full shape before use.
func (b *batch) call(signature string, addresses ...string) *string {
	return b.callAt(b.core, signature, addresses...)
}
func (b *batch) callAt(target, signature string, addresses ...string) *string {
	data := crypto.Keccak256([]byte(signature))[:4]
	for _, addr := range addresses {
		word := common.HexToHash(addr)
		data = append(data, word[:]...)
	}
	return b.add("eth_call", map[string]string{"to": target, "data": hexutil.Encode(data)})
}
func (b *batch) storage(slot common.Hash) *string {
	return b.add("eth_getStorageAt", b.core, slot)
}

func (b *batch) run(ctx context.Context, client *rpc.Client) error {
	if err := client.BatchCallContext(ctx, b.calls); err != nil {
		return err
	}
	for i, c := range b.calls {
		if c.Error != nil {
			return fmt.Errorf("lunarbase-v2: %s[%d]: %w", c.Method, i, c.Error)
		}
	}
	return nil
}

type words []uint256.Int

func decode(raw *string, count int) words {
	data, err := hexutil.Decode(*raw)
	check(err == nil && len(data) == 32*count)
	out := make(words, count)
	for i := range out {
		out[i].SetBytes32(data[32*i:])
	}
	return out
}
func (w words) u(index, width int) uint64 {
	check(w[index].BitLen() <= width)
	return w[index].Uint64()
}
func (w words) flag(i int) bool { return w.u(i, 1) == 1 }
func (w words) signed(i int, width uint) int64 {
	var extended uint256.Int
	extended.ExtendSign(&w[i], uint256.NewInt(uint64(width/8-1)))
	check(extended == w[i])
	return int64(w[i].Uint64())
}

type assetReads struct {
	balance, reserves, liability, partner *string
	native                                bool
}

func (b *batch) asset(address, router string) assetReads {
	a := assetReads{reserves: b.call("reserves(address)", address),
		liability: b.call("assetLiabilityState(address)", address),
		partner:   b.call("partners(address,address)", router, address),
		native:    valueobject.IsNative(address),
	}
	if a.native {
		a.balance = b.add("eth_getBalance", b.core)
	} else {
		a.balance = b.callAt(address, "balanceOf(address)", b.core)
	}
	return a
}

func (a assetReads) parse() (Asset, Partner, uint256.Int) {
	r, l, p := decode(a.reserves, 5), decode(a.liability, 4), decode(a.partner, 7)
	for i := range r {
		check(r[i].BitLen() <= 128)
	}
	check(p[0].BitLen() <= 128)
	asset := Asset{
		TreasuryFees: r[1], PartnerFees: r[2], EscrowedAssets: r[3],
		LP: LPState{ClaimLiability: l[0], ClaimLiabilityRemainder: l[1], WeightedYieldRateBps: l[2], LastAccruedAt: l.u(3, 40)},
	}
	if a.native {
		check(asset.Balance.SetFromHex(*a.balance) == nil)
	} else {
		asset.Balance = decode(a.balance, 1)[0]
	}
	partner := Partner{CumulativeFees: p[0], Remainder: uint32(p.u(2, 32)), SharePpm: uint32(p.u(3, 24)), MarkupPpm: uint32(p.u(4, 24)), Active: p.u(5, 8) != 0}
	return asset, partner, r[4]
}
