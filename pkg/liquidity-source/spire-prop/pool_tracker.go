package spireprop

import (
	"context"
	"fmt"
	"math/big"
	"time"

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
	RefSqrtX96             *big.Int
	RefEpoch               uint8
	BandPpm                uint32
	OffsetStepPpb          uint32
	Lot                    *big.Int
	AgeStepPips            uint16
	AgeSlopePipsPerBlock   uint16
	ProtocolFeePips        uint16
	Oracle                 common.Address
	OracleKind             uint8
	OracleMaxAge           uint32
	B20Registry            common.Address
	CachedMultiplier       *big.Int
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
	LastRefUpdateTs        *big.Int
	Pricer                 common.Address
	PricerVersion          uint16
}

type rpcTokenState struct {
	CumAtoms         *big.Int
	ProtocolFeesOwed *big.Int
	BucketAvail      *big.Int
	BucketCap        *big.Int
	RefillRatePerSec uint64
	LastRefillTs     *big.Int
}

type rpcPairState struct {
	Config           rpcPairConfig
	BaseState        rpcTokenState
	QuoteState       rpcTokenState
	Word             *big.Int
	NetAtoms         *big.Int
	FreeBaseBalance  *big.Int
	FreeQuoteBalance *big.Int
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

func bigToU256(dst *uint256.Int, src *big.Int) bool {
	return src != nil && src.Sign() >= 0 && !dst.SetFromBig(src)
}

func bigToI256(dst *int256.Int, src *big.Int) bool {
	return src != nil && !dst.SetFromBig(src)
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
	if !validAddress(static.Vault) || !validAddress(static.Entrypoint) {
		return p, fmt.Errorf("%w: vault/entrypoint address", ErrInvalidState)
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
	var priority, defaultPricer = new(big.Int), common.Address{}
	var approved bool
	req := t.client.NewRequest().SetContext(ctx).SetBlockHash(header.Hash())
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: static.Vault, Method: "getPairState", Params: []any{base}}, []any{&result})
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: static.Vault, Method: "callerSurchargePips", Params: []any{executor, base}}, []any{&surcharge})
	req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: static.Vault, Method: "priorityFeePips",
		Params: []any{base, new(big.Int).SetUint64(t.config.PriorityTipWei)}}, []any{&priority})
	req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: t.config.Factory, Method: "DEFAULT_PRICER"}, []any{&defaultPricer})
	req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: t.config.Factory, Method: "isApprovedVault", Params: []any{vault}}, []any{&approved})
	response, err := req.Aggregate()
	if err != nil {
		return p, err
	}
	if response.BlockNumber == nil || response.BlockNumber.Cmp(header.Number) != 0 || !priority.IsUint64() ||
		priority.Uint64() >= maxTotalFeePips {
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
		PriorityPips:         uint32(priority.Uint64()),
		ExecutionLagBlocks:   t.config.ExecutionLagBlocks,
		Paused:               cfg.Paused || !cfg.Listed || cfg.Pricer != defaultPricer || !approved,
		B20Paused:            state.B20Paused,
	}
	if !bigToU256(&extra.Word, state.Word) ||
		!bigToU256(&extra.RefSqrtX96, cfg.RefSqrtX96) ||
		!bigToU256(&extra.Lot, cfg.Lot) ||
		!bigToI256(&extra.CumAtoms, state.BaseState.CumAtoms) ||
		!bigToU256(&extra.FreeBaseBalance, state.FreeBaseBalance) ||
		!bigToU256(&extra.FreeQuoteBalance, state.FreeQuoteBalance) ||
		!bigToU256(&extra.BaseBucketAvail, state.BaseState.BucketAvail) ||
		!bigToU256(&extra.QuoteBucketAvail, state.QuoteState.BucketAvail) {
		return p, ErrInvalidState
	}
	if err = extra.validate(); err != nil {
		return p, err
	}
	encoded, err := json.Marshal(&extra)
	if err != nil {
		return p, err
	}
	reserves := extra.reserves()
	p.Extra, p.BlockNumber, p.Timestamp = string(encoded), header.Number.Uint64(), time.Now().Unix()
	p.Reserves = entity.PoolReserves{reserves[0].String(), reserves[1].String()}
	return p, nil
}
