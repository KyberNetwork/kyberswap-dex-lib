package lunarbasev2

import (
	"errors"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeLunarBaseV2
	// Direct swaps on the funded BSC fork used estimates of 147k–225k gas.
	defaultGas = 250_000
)

var errInvalidPool = errors.New("lunarbase-v2: invalid pool or routing context")

type StaticExtra struct {
	Core   string `json:"core"`
	Base   string `json:"base"`
	Cash   string `json:"cash"`
	LaneID uint64 `json:"laneId"`
}

func (m StaticExtra) id() string { return m.Core + ":" + strconv.FormatUint(m.LaneID, 10) }
func (m StaticExtra) token() string {
	return valueobject.WrapNativeLower(m.Base, valueobject.ChainIDBSC)
}

type Extra struct {
	Snapshot    Snapshot `json:"state"`
	BlockHash   string   `json:"blockHash"`
	Timestamp   uint64   `json:"timestamp"`
	Router      string   `json:"router"`
	Origin      string   `json:"origin"`
	Whitelisted bool     `json:"whitelisted"`
	Enabled     bool     `json:"enabled"`
	Unsupported bool     `json:"unsupported"`
}

type PoolMeta struct {
	Core              string `json:"core"`
	LaneID            uint64 `json:"laneId"`
	AssetIn           string `json:"assetIn"`
	AssetOut          string `json:"assetOut"`
	BlockNumber       uint64 `json:"blockNumber"`
	BlockHash         string `json:"blockHash"`
	ApprovalAddress   string `json:"approvalAddress,omitempty"`
	Router            string `json:"router"`
	Origin            string `json:"origin"`
	ValidThroughBlock uint64 `json:"validThroughBlock"`
}

func validAddress(s string) bool {
	return len(s) == 42 && strings.HasPrefix(s, "0x") && common.IsHexAddress(s) && !valueobject.IsZero(s)
}

func (s *Snapshot) reserves(timestamp uint64) (res [2]uint256.Int, err error) {
	defer catchDomain(&err)
	return [2]uint256.Int{s.Base.reserve(timestamp).available.v, s.Cash.reserve(timestamp).available.v}, nil
}

func buildEntity(dex string, m StaticExtra, e Extra, block uint64) (entity.Pool, error) {
	reserves, err := e.Snapshot.reserves(e.Timestamp)
	if err != nil {
		return entity.Pool{}, err
	}
	extra, err := json.Marshal(&e)
	if err != nil {
		return entity.Pool{}, err
	}
	p, err := newEntity(dex, m)
	if err != nil {
		return p, err
	}
	p.Extra, p.BlockNumber, p.Timestamp = string(extra), block, int64(e.Timestamp)
	p.Reserves = entity.PoolReserves{reserves[0].Dec(), reserves[1].Dec()}
	return p, nil
}

func newEntity(dex string, m StaticExtra) (entity.Pool, error) {
	static, err := json.Marshal(m)
	if err != nil {
		return entity.Pool{}, err
	}
	return entity.Pool{
		Type: DexType, Exchange: dex, Address: m.id(),
		Tokens:   []*entity.PoolToken{{Address: m.token(), Swappable: true}, {Address: m.Cash, Swappable: true}},
		Reserves: entity.PoolReserves{"0", "0"}, StaticExtra: string(static),
	}, nil
}
