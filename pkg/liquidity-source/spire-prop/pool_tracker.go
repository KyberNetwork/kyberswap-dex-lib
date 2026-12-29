package spireprop

import (
	"context"
	"fmt"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/i256"
	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltracker "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type rpcPairConfig struct {
	QuoteStore             common.Address
	RefSqrtX96             *uint256.Int
	RefEpoch               uint8
	BandPpm                uint32
	OffsetStepPpb          uint32
	Lot                    *uint256.Int
	AgeStepPips            uint16
	AgeSlopePipsPerBlock   uint16
	ProtocolFeePips        uint16
	Oracle                 common.Address
	OracleKind             uint8
	OracleMaxAge           uint32
	B20Registry            common.Address
	CachedMultiplier       *uint256.Int
	BaseDecimals           uint8
	QuoteDecimals          uint8
	Listed                 bool
	Paused                 bool
	MinCliffBlocks         uint16
	MaxAgeBlocks           uint16
	PriorityTipFloorMwei   uint16
	PriorityPipsPerMwei    uint16
	PriorityCapPips        uint16
	PendingProtocolFeePips uint16
	HasPendingProtocolFee  bool
	LastRefUpdateTs        *uint256.Int
	Pricer                 common.Address
	PricerVersion          uint16
}

type rpcTokenState struct {
	CumAtoms         *int256.Int
	ProtocolFeesOwed *uint256.Int
	BucketAvail      *uint256.Int
	BucketCap        *uint256.Int
	RefillRatePerSec uint64
	LastRefillTs     *uint256.Int
}

type rpcPairState struct {
	Config           rpcPairConfig
	BaseState        rpcTokenState
	QuoteState       rpcTokenState
	Word             *uint256.Int
	NetAtoms         *int256.Int
	FreeBaseBalance  *uint256.Int
	FreeQuoteBalance *uint256.Int
	B20Paused        bool
	QuoteData        []byte
}

type PoolTracker struct {
	config Config
	client *ethrpc.Client
}

var (
	_                   = pooltracker.RegisterFactoryCE(DexType, NewPoolTracker)
	_ pool.IPoolTracker = (*PoolTracker)(nil)
)

func NewPoolTracker(config *Config, client *ethrpc.Client) (*PoolTracker, error) {
	if config == nil {
		return nil, fmt.Errorf("%w: config required", ErrInvalidState)
	}
	if err := config.validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{config: *config, client: client}, nil
}

// set copies src into dst and reports whether the call returned a value.
func set(dst, src *uint256.Int) bool {
	if src == nil {
		return false
	}
	dst.Set(src)
	return true
}

func (t *PoolTracker) GetNewPoolState(ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams) (entity.Pool, error) {
	if len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil ||
		!validAddress(p.Tokens[0].Address) || !validAddress(p.Tokens[1].Address) {
		return p, ErrInvalidToken
	}
	var static StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &static); err != nil {
		return p, err
	}
	if !validAddress(static.Vault) {
		return p, fmt.Errorf("%w: vault address", ErrInvalidState)
	}
	vault := common.HexToAddress(static.Vault)
	base, quote := common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)
	if base == quote || p.Address != pairAddress(vault, base) {
		return p, ErrInvalidState
	}

	header, err := t.client.GetETHClient().HeaderByNumber(ctx, nil)
	if err != nil {
		return p, err
	}
	if !header.Number.IsUint64() || header.Number.Sign() <= 0 {
		return p, ErrInvalidState
	}
	executor := common.HexToAddress(t.config.Executor)
	var result struct{ State rpcPairState }
	var surcharge uint32
	var defaultPricer common.Address
	var approved bool
	req := t.client.NewRequest().SetContext(ctx).SetBlockHash(header.Hash())
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: static.Vault, Method: "getPairState", Params: []any{base}}, []any{&result})
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: static.Vault, Method: "callerSurchargePips", Params: []any{executor, base}}, []any{&surcharge})
	req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: t.config.Factory, Method: "DEFAULT_PRICER"}, []any{&defaultPricer})
	req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: t.config.Factory, Method: "isApprovedVault", Params: []any{vault}}, []any{&approved})
	response, err := req.Aggregate()
	if err != nil {
		return p, err
	}
	if response.BlockNumber == nil || response.BlockNumber.Cmp(header.Number) != 0 {
		return p, ErrInvalidState
	}

	state := result.State
	cfg := state.Config
	// The extension marks a pair custom exactly when its pricer is not DEFAULT_PRICER;
	// only the default pricer's math is ported.
	extra := Extra{
		BlockTimestamp:       header.Time,
		BandPpm:              cfg.BandPpm,
		OffsetStepPpb:        cfg.OffsetStepPpb,
		RefEpoch:             cfg.RefEpoch,
		MinCliffBlocks:       cfg.MinCliffBlocks,
		MaxAgeBlocks:         uint32(cfg.MaxAgeBlocks),
		AgeStepPips:          cfg.AgeStepPips,
		AgeSlopePipsPerBlock: cfg.AgeSlopePipsPerBlock,
		ProtocolFeePips:      cfg.ProtocolFeePips,
		CallerSurchargePips:  surcharge,
		ExecutionLagBlocks:   t.config.ExecutionLagBlocks,
		Paused:               cfg.Paused || !cfg.Listed || cfg.Pricer != defaultPricer || !approved,
		B20Paused:            state.B20Paused,
	}
	if state.BaseState.CumAtoms == nil ||
		!set(&extra.Word, state.Word) ||
		!set(&extra.RefSqrtX96, cfg.RefSqrtX96) ||
		!set(&extra.Lot, cfg.Lot) ||
		!set(&extra.FreeBaseBalance, state.FreeBaseBalance) ||
		!set(&extra.FreeQuoteBalance, state.FreeQuoteBalance) ||
		!set(&extra.BaseBucketAvail, state.BaseState.BucketAvail) ||
		!set(&extra.QuoteBucketAvail, state.QuoteState.BucketAvail) {
		return p, ErrInvalidState
	}
	extra.CumAtoms = *i256.UnsafeToUInt256(state.BaseState.CumAtoms) // two's complement
	if err = extra.validate(); err != nil {
		return p, err
	}
	encoded, err := json.Marshal(&extra)
	if err != nil {
		return p, err
	}
	reserves := extra.reserves()
	p.Extra, p.BlockNumber, p.Timestamp = string(encoded), header.Number.Uint64(), time.Now().Unix()
	p.Reserves = entity.PoolReserves{reserves[0].Dec(), reserves[1].Dec()}
	return p, nil
}
