package efficientprop

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
	// desks is the maker gate: the desk contracts whose listings are listed
	desks *approvedDesks
	// ids are those desks' ids on each front, by which their slot maps are read
	ids *deskIDs
}

var _ = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolsListUpdater, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolsListUpdater{cfg: cfg, ethrpcClient: ethrpcClient, desks: newApprovedDesks(cfg),
		ids: newDeskIDs()}, nil
}

// listing is one listing id the front answers for, with its door's address.
type listing struct {
	id   uint32
	view DoorView
	door common.Address
}

// GetNewPools lists one pool per listing door of every configured front, of the approved desks' listings. Anyone may
// reserve a listing id and none is ever freed, so the lister walks no ids: it reads the slot map of each approved desk
// (deskListings), which names the listings bound to it whatever ids others hold, and for those alone front.doorView(id)
// and factory.doorOf(id). It keeps the live listings (doorView's flags bit 0) of an approved desk: a retired one never
// fills again, and one whose doorView names another desk has left the slot that still names it. A door exists only
// once someone opened it, so it keeps the doors whose immutables name that front, that listing and its pair (a door
// never opened has no code and answers none). Every read of one front is pinned to one block. Doors open at any time,
// so the desks' listings are read on every poll, and the doors the last poll did not list are returned. The front's
// state, not the factory's ListingDoorOpened log, decides: a door is listed only while its listing is live, which the
// state says and no creation log does. A front that cannot be read, its factory, its ids word or a desk's slot map,
// is skipped and logged; the poll fails only when every front does.
//
// The metadata is the doors listed at the last poll, by front: a listing delisted leaves it, so one relisted is
// returned again. A front skipped keeps its doors there. Metadata the lister cannot read names no door, and the full
// list is returned: the caller skips pools it already has.
func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	var before map[string][]string
	if len(metadataBytes) != 0 {
		if err := json.Unmarshal(metadataBytes, &before); err != nil {
			logger.WithFields(logger.Fields{"dexId": u.cfg.dexID()}).
				Warnf("efficient-prop: the lister's metadata is not read, every door is returned: %v", err)
			before = nil
		}
	}
	known := map[string]bool{}
	for _, doors := range before {
		for _, door := range doors {
			known[door] = true
		}
	}
	// polls may be further apart than a desk list lasts, so this one waits for the list where it holds none that rules
	u.desks.settle(ctx)
	// the desks that rule now, after the wait: theirs are the slot maps this poll reads
	approved := u.desks.list()
	listed := make(map[string][]string, len(u.cfg.Fronts))
	var pools []entity.Pool
	var errs []error
	for _, f := range u.cfg.Fronts {
		front := strings.ToLower(f.Address)
		ps, err := u.listFront(ctx, f, approved, time.Now().Unix())
		if err != nil {
			logger.WithFields(logger.Fields{"dexId": u.cfg.dexID(), "front": f.Address}).
				Warnf("efficient-prop: listing the front's doors failed: %v", err)
			errs = append(errs, err)
			listed[front] = before[front]
			continue
		}
		listed[front] = make([]string, 0, len(ps))
		for _, p := range ps {
			listed[front] = append(listed[front], p.Address)
			if !known[p.Address] {
				pools = append(pools, p)
			}
		}
	}
	u.warnUnfound(approved)
	if len(errs) == len(u.cfg.Fronts) {
		return nil, metadataBytes, errors.Join(errs...)
	}
	next, err := json.Marshal(listed)
	if err != nil {
		return nil, metadataBytes, err
	}
	return pools, next, nil
}

// warnUnfound logs each of approved that is no desk of any configured front, once, by its address: no listing is
// found by it. The other desks are read as usual.
func (u *PoolsListUpdater) warnUnfound(approved []common.Address) {
	fronts := make([]common.Address, len(u.cfg.Fronts))
	for k, f := range u.cfg.Fronts {
		fronts[k] = common.HexToAddress(f.Address)
	}
	for _, a := range u.ids.unfoundOf(approved, fronts) {
		logger.WithFields(logger.Fields{"dexId": u.cfg.dexID(), "desk": hexutil.Encode(a[:])}).
			Warn("efficient-prop: an approved desk contract is no desk of a configured front: it lists nothing")
	}
}

func (u *PoolsListUpdater) listFront(ctx context.Context, f Front, approved []common.Address,
	now int64) ([]entity.Pool, error) {
	front := common.HexToAddress(f.Address)

	// the factory must serve this front, a door forwarding to its factory's front whatever the config says, and
	// answer its door code hash (the config names none; the doors listed are the ones the factory's own doorOf names)
	var factoryFront common.Address
	var codehash, cell common.Hash
	var ids [][32]byte
	req := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: factoryABI, Target: f.DoorFactory, Method: "FRONT"}, []any{&factoryFront}).
		AddCall(&ethrpc.Call{ABI: factoryABI, Target: f.DoorFactory, Method: "DOOR_CODEHASH"}, []any{&codehash}).
		AddCall(&ethrpc.Call{ABI: frontABI, Target: f.Address, Method: "CELL_CODEHASH"}, []any{&cell}).
		AddCall(idsCall(f.Address, &ids))
	resp, err := u.cfg.tryHead(req)
	if err != nil {
		return nil, err
	}
	if resp.BlockNumber == nil {
		return nil, ErrNoBlockNumber
	}
	if factoryFront != front {
		return nil, fmt.Errorf("%w: factory %s answers front %s", ErrFrontMismatch, f.DoorFactory,
			hexutil.Encode(factoryFront[:]))
	}
	if len(resp.Result) < 2 || !resp.Result[1] || codehash == (common.Hash{}) {
		return nil, fmt.Errorf("%w: factory %s answers no door codehash", ErrDoorCodehash, f.DoorFactory)
	}
	// the front must answer the desk code hash the config names, which names each listing's desk contract (the maker
	// gate), or the tracker could quote none of its listings
	if len(resp.Result) != 4 || !resp.Result[2] || cell != common.HexToHash(f.CellCodehash) {
		return nil, fmt.Errorf("%w: front %s answers %s, the config names %s", ErrCellCodehash, f.Address,
			hexutil.Encode(cell[:]), f.CellCodehash)
	}
	// the last desk id the front has given, up to which the approved desks' ids are searched
	last, err := lastDesk(resp.Result[3], ids)
	if err != nil {
		return nil, err
	}
	block := resp.BlockNumber

	listings, err := u.scanListings(ctx, f, codehash, cell, approved, last, block)
	if err != nil {
		return nil, err
	}
	listings, err = u.matchingDoors(ctx, front, listings, block)
	if err != nil {
		return nil, err
	}

	pools := make([]entity.Pool, 0, len(listings))
	for _, l := range listings {
		staticExtra, err := json.Marshal(StaticExtra{
			Front:   hexutil.Encode(front[:]),
			Listing: l.id,
			Custody: hexutil.Encode(l.view.Pool[:]),
			Door:    hexutil.Encode(l.door[:]),
		})
		if err != nil {
			return nil, err
		}
		pools = append(pools, entity.Pool{
			Address:   hexutil.Encode(l.door[:]),
			Exchange:  u.cfg.dexID(),
			Type:      DexType,
			Timestamp: now,
			Reserves:  entity.PoolReserves{"0", "0"},
			Tokens: []*entity.PoolToken{
				{Address: hexutil.Encode(l.view.Token0[:]), Swappable: true},
				{Address: hexutil.Encode(l.view.Token1[:]), Swappable: true},
			},
			Extra:       "{}",
			StaticExtra: string(staticExtra),
		})
	}
	return pools, nil
}

// scanListings reads the listings the slot maps of f's desks among approved name (deskListings), and keeps the live
// ones of an approved desk (the maker gate, approvedDesks) whose tip cap is at the configured floor or above it.
func (u *PoolsListUpdater) scanListings(ctx context.Context, f Front, doorHash, cellHash common.Hash,
	approved []common.Address, last uint32, block *big.Int) ([]listing, error) {
	front := common.HexToAddress(f.Address)
	ids, _, err := u.deskListings(ctx, f, cellHash, approved, last, block)
	if err != nil {
		return nil, err
	}
	// retired or delisted, a tip cap under the configured floor, or a desk not approved (the listing left the slot
	// that names it for another desk, or for none): it is left out, and the others are read
	return u.scan(ctx, f, doorHash, block, ids, func(v DoorView) bool {
		return v.Flags&flagLive != 0 && u.cfg.tipCapOK(tipCapWei(v.TipCap)) && v.Desk != 0 &&
			u.desks.approved(ctx, deskContractOf(front, cellHash, v.Desk))
	})
}

// scan reads doorView and doorOf of the listings ids at block, scanBatch a multicall, and keeps those keep answers
// true for, in the order of ids. A read that fails is the front's failed read: no listing is dropped for it.
func (u *PoolsListUpdater) scan(ctx context.Context, f Front, doorHash common.Hash, block *big.Int, ids []uint32,
	keep func(DoorView) bool) ([]listing, error) {
	var out []listing
	for lo := 0; lo < len(ids); lo += scanBatch {
		batch := ids[lo:min(lo+scanBatch, len(ids))]
		views := make([]doorViewOut, len(batch))
		doors := make([]common.Address, len(batch))
		req := u.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
		for k, id := range batch {
			req.AddCall(viewCall(f.Address, id, &views[k]))
			req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: f.DoorFactory, Method: "doorOf",
				Params: []any{big.NewInt(int64(id))}}, []any{&doors[k]})
		}
		resp, err := tryAll(req)
		if err != nil {
			return nil, err
		}
		for k, id := range batch {
			v := views[k].View
			// doorView never reverts: one that does not answer is no listing that is gone
			if !resp.Result[2*k] {
				return nil, fmt.Errorf("efficient-prop: doorView(%d) failed", id)
			}
			// an answer of another layout refuses the front: it is never read as a listing never reserved
			if err := viewOf(v); err != nil {
				return nil, err
			}
			// zeros are a listing the front never reserved, which no slot of this block's names
			if v.Pool == (common.Address{}) {
				continue
			}
			if !resp.Result[2*k+1] || doors[k] == (common.Address{}) {
				return nil, fmt.Errorf("efficient-prop: doorOf(%d) failed", id)
			}
			if !keep(v) {
				continue
			}
			// the factory's door is the CREATE2 child of the listing id under its door code hash, which is what the
			// parser names a door by: a listing whose doorOf says another is left out
			if want := doorOf(f, doorHash, id); hexutil.Encode(doors[k][:]) != want {
				logger.WithFields(logger.Fields{"dexId": u.cfg.dexID(), "front": f.Address, "listing": id}).
					Warnf("efficient-prop: the factory's doorOf is not the CREATE2 door of the listing: %s, not %s",
						hexutil.Encode(doors[k][:]), want)
				continue
			}
			out = append(out, listing{id: id, view: v, door: doors[k]})
		}
	}
	return out, nil
}

// matchingDoors keeps the doors whose immutables are the front's, the listing's and the listing's pair. A door not
// yet opened has no code: its calls succeed with no data, which leaves every immutable zero, so it is not kept.
func (u *PoolsListUpdater) matchingDoors(ctx context.Context, front common.Address, listings []listing,
	block *big.Int) ([]listing, error) {
	if len(listings) == 0 {
		return nil, nil
	}
	type immutables struct {
		front, token0, token1 common.Address
		listing               *big.Int
	}
	out := listings[:0:0]
	// scanBatch doors a multicall, as the scan reads its ids
	for start := 0; start < len(listings); start += scanBatch {
		batch := listings[start:min(start+scanBatch, len(listings))]
		got := make([]immutables, len(batch))
		req := u.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block)
		for k, l := range batch {
			door := l.door.Hex()
			req.AddCall(&ethrpc.Call{ABI: doorABI, Target: door, Method: "FRONT"}, []any{&got[k].front})
			req.AddCall(&ethrpc.Call{ABI: doorABI, Target: door, Method: "LISTING"}, []any{&got[k].listing})
			req.AddCall(&ethrpc.Call{ABI: doorABI, Target: door, Method: "TOKEN0"}, []any{&got[k].token0})
			req.AddCall(&ethrpc.Call{ABI: doorABI, Target: door, Method: "TOKEN1"}, []any{&got[k].token1})
		}
		resp, err := tryAll(req)
		if err != nil {
			return nil, err
		}
		for k, l := range batch {
			g := got[k]
			ok := resp.Result[4*k] && resp.Result[4*k+1] && resp.Result[4*k+2] && resp.Result[4*k+3] &&
				g.front == front && g.listing != nil && g.listing.Cmp(big.NewInt(int64(l.id))) == 0 &&
				g.token0 == l.view.Token0 && g.token1 == l.view.Token1 &&
				g.token0 != (common.Address{}) && g.token0.Cmp(g.token1) < 0
			if ok {
				out = append(out, l)
			}
		}
	}
	return out, nil
}
