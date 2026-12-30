package flooramm

import (
	"context"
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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

// PoolsListUpdater discovers launches on-chain: ids are sequential from 1, `launchCount()` is the last.
type PoolsListUpdater struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

type Metadata struct {
	// Offset is the last launch id listed.
	Offset uint64 `json:"offset"`
	// Unlisted are the launches skipped because their quote was not listed; each pass re-reads their quote's registry
	// entry and lists a launch once its quote is listed.
	Unlisted []unlistedLaunch `json:"unlisted,omitempty"`
}

// unlistedLaunch is a launch held back until its quote is listed.
type unlistedLaunch struct {
	ID    uint64         `json:"id"`
	Token common.Address `json:"token"`
	Quote common.Address `json:"quote"`
}

func NewPoolsListUpdater(config *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{config: config, ethrpcClient: ethrpcClient}
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	var md Metadata
	if len(metadataBytes) > 0 {
		if err := json.Unmarshal(metadataBytes, &md); err != nil {
			return nil, metadataBytes, err
		}
	}
	var count *big.Int
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: floorAmmABI, Target: u.config.FloorAmm, Method: methodLaunchCount,
	}, []any{&count}).Call(); err != nil {
		return nil, metadataBytes, err
	}
	limit := uint64(u.config.NewPoolLimit)
	if limit == 0 {
		limit = defaultNewPoolLimit
	}
	last := max(md.Offset, min(count.Uint64(), md.Offset+limit))

	// the launches held back earlier come first (their quote may be listed now), then the new ids
	launches := append([]unlistedLaunch(nil), md.Unlisted...)
	fresh := make([]unlistedLaunch, 0, last-md.Offset)
	if last > md.Offset {
		req := u.ethrpcClient.NewRequest().SetContext(ctx)
		for id := md.Offset + 1; id <= last; id++ {
			fresh = append(fresh, unlistedLaunch{ID: id})
		}
		for i := range fresh {
			id := new(big.Int).SetUint64(fresh[i].ID)
			req.AddCall(&ethrpc.Call{ABI: floorAmmABI, Target: u.config.FloorAmm, Method: methodLaunchToken,
				Params: []any{id}}, []any{&fresh[i].Token})
			req.AddCall(&ethrpc.Call{ABI: floorAmmABI, Target: u.config.FloorAmm, Method: methodLaunchQuote,
				Params: []any{id}}, []any{&fresh[i].Quote})
		}
		if _, err := req.Aggregate(); err != nil {
			return nil, metadataBytes, err
		}
	}
	launches = append(launches, fresh...)
	if len(launches) == 0 {
		return nil, metadataBytes, nil
	}
	entries, err := u.quoteEntries(ctx, launches)
	if err != nil {
		return nil, metadataBytes, err
	}
	keep, still := vetLaunches(launches, entries, u.config.RouteUnlisted)
	pools := make([]entity.Pool, 0, len(keep))
	for _, l := range keep {
		isNative := l.Quote == (common.Address{})
		quote := hexutil.Encode(l.Quote[:])
		if isNative {
			quote = strings.ToLower(valueobject.WrappedNativeMap[u.config.ChainID])
		}
		token := hexutil.Encode(l.Token[:])
		staticExtra, err := json.Marshal(StaticExtra{
			FloorAmm: strings.ToLower(u.config.FloorAmm), LaunchID: l.ID, IsNative: isNative,
		})
		if err != nil {
			return nil, metadataBytes, err
		}
		pools = append(pools, entity.Pool{
			Address:     token, // one launch per token
			Exchange:    u.config.DexID,
			Type:        DexType,
			Timestamp:   time.Now().Unix(),
			Reserves:    entity.PoolReserves{"0", "0"},
			Tokens:      []*entity.PoolToken{{Address: quote, Swappable: true}, {Address: token, Swappable: true}},
			Extra:       "{}",
			StaticExtra: string(staticExtra),
		})
	}
	for _, l := range still {
		if l.ID > md.Offset {
			logger.Infof("floor-amm: launch %d: quote %s is not listed, held back", l.ID, l.Quote.Hex())
		}
	}
	newMd, err := json.Marshal(Metadata{Offset: last, Unlisted: still})
	if err != nil {
		return nil, metadataBytes, err
	}
	return pools, newMd, nil
}

// vetLaunches applies quoteVetted to each launch: which to list, and which to hold back for a later pass.
func vetLaunches(launches []unlistedLaunch, entries map[common.Address]*quoteEntry,
	routeUnlisted bool) (keep, still []unlistedLaunch) {
	for _, l := range launches {
		if quoteVetted(entries[l.Quote], routeUnlisted) {
			keep = append(keep, l)
		} else {
			still = append(still, l)
		}
	}
	return keep, still
}

// quoteEntries reads the registry's entry of each quote, once per quote.
func (u *PoolsListUpdater) quoteEntries(ctx context.Context, launches []unlistedLaunch) (map[common.Address]*quoteEntry, error) {
	entries := map[common.Address]*quoteEntry{}
	if u.config.RouteUnlisted {
		return entries, nil
	}
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for _, l := range launches {
		if entries[l.Quote] != nil {
			continue
		}
		e := &quoteEntryOut{}
		entries[l.Quote] = &e.Entry
		req.AddCall(&ethrpc.Call{ABI: floorAmmABI, Target: u.config.FloorAmm, Method: methodQuoteEntry,
			Params: []any{l.Quote}}, []any{e})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}
	return entries, nil
}
