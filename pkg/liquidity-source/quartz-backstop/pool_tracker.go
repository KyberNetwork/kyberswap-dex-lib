package quartzbackstop

import (
	"context"
	"fmt"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// probeShares is the amount the tracker asks the source to preview, to check that the conversion
// this package reproduces is still the source's.
var probeShares = new(uint256.Int).AddUint64(big256.TenPow(24), 1)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{config: cfg, ethrpcClient: ethrpcClient}, nil
}

// GetNewPoolState reads the vault and its share token in one multicall pinned to one block.
func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil {
		return entity.Pool{}, ErrInvalidPool
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return entity.Pool{}, err
	}
	preview := "previewRedeem"
	switch staticExtra.Kind {
	case kindCooldown:
	case kindAxis:
		preview = "convertToAssets"
	default:
		return entity.Pool{}, fmt.Errorf("%w: kind %d", ErrInvalidPool, staticExtra.Kind)
	}

	vault, share := p.Address, p.Tokens[0].Address
	var out [8][32]byte
	resp, err := t.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "referenceAssets"}, []any{&out[0]}).
		AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "totalPendingFace"}, []any{&out[1]}).
		AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "idleCash"}, []any{&out[2]}).
		AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "epochRoom"}, []any{&out[3]}).
		AddCall(&ethrpc.Call{ABI: shareABI, Target: share, Method: "totalAssets"}, []any{&out[4]}).
		AddCall(&ethrpc.Call{ABI: shareABI, Target: share, Method: "totalSupply"}, []any{&out[5]}).
		AddCall(&ethrpc.Call{ABI: shareABI, Target: share, Method: "cooldownDuration"}, []any{&out[6]}).
		// go-ethereum packs a uint256 argument only from its arbitrary-precision type: ToBig, at this edge only
		AddCall(&ethrpc.Call{ABI: shareABI, Target: share, Method: preview, Params: []any{probeShares.ToBig()}},
			[]any{&out[7]}).
		TryBlockAndAggregate()
	if err != nil {
		return entity.Pool{}, err
	}
	if resp.BlockNumber == nil || !resp.BlockNumber.IsUint64() || len(resp.Result) != len(out) {
		return entity.Pool{}, fmt.Errorf("%w: multicall", ErrInvalidState)
	}

	var values [len(out)]*uint256.Int
	sourceOK := true
	for i := range out {
		if resp.Result[i] {
			values[i] = word(&out[i])
			continue
		}
		if i < 4 {
			return entity.Pool{}, fmt.Errorf("%w: vault view %d", ErrInvalidState, i)
		}
		values[i], sourceOK = new(uint256.Int), false
	}
	extra := Extra{
		ReferenceAssets:  values[0],
		TotalPendingFace: values[1],
		IdleCash:         values[2],
		EpochRoom:        values[3],
		ShareTotalAssets: values[4],
		ShareTotalSupply: values[5],
		CooldownDuration: values[6],
	}
	if sourceOK {
		if face, ok := shareFace(staticExtra.Kind, probeShares, extra.ShareTotalAssets,
			extra.ShareTotalSupply); !ok || !face.Eq(values[7]) {
			logger.WithFields(logger.Fields{"pool": vault, "source": share, "preview": values[7].Dec(),
				"reproduced": face.Dec()}).Warn("quartz-backstop: source preview differs, not quoting")
			sourceOK = false
		}
	}
	extra.SourceOK = sourceOK

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return entity.Pool{}, err
	}
	shares, payout := maxSale(staticExtra.Kind, &extra)
	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{shares.Dec(), payout.Dec()}
	p.BlockNumber = resp.BlockNumber.Uint64()
	p.Timestamp = time.Now().Unix()
	return p, nil
}

// maxSale is the largest sale the vault can take right now, as [shares, payout asset]: the most
// one sale can pay (idle cash, the single-buy cap and the epoch room), and the shares whose face is
// that much. It is zero while the vault does not quote.
func maxSale(kind uint8, extra *Extra) (shares, payout uint256.Int) {
	if !extra.SourceOK || extra.ReferenceAssets.IsZero() {
		return shares, payout
	}
	single, err := mul(extra.ReferenceAssets, uSingleBuyBps)
	if err != nil {
		return shares, payout
	}
	single.Div(&single, uBps)
	most := big256.Min(big256.Min(&single, extra.EpochRoom), extra.IdleCash)
	s, ok := sharesForFace(kind, most, extra.ShareTotalAssets, extra.ShareTotalSupply)
	if !ok {
		return shares, payout
	}
	return s, *most
}
