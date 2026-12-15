package lunarbasev2

import (
	"errors"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// BNB lane responses from the funded BSC fork at block 139494013.
type forkRPC struct{ fault string }

func (f forkRPC) ChainId() hexutil.Uint64 { return 56 }

func (f forkRPC) GetBlockByNumber(tag string, _ bool) head {
	h := head{Hash: common.HexToHash(hash), Number: 139494013, Timestamp: 1797339741}
	if tag != "latest" && f.fault == "reorg" {
		h.Hash[0]++
	}
	return h
}

func pinned(block rpc.BlockNumberOrHash) bool {
	return block.BlockHash != nil && *block.BlockHash == common.HexToHash(hash) && block.RequireCanonical
}

func (f forkRPC) GetBalance(address string, block rpc.BlockNumberOrHash) (string, error) {
	if address != coreAddress || !pinned(block) {
		return "", errInvalidPool
	}
	return "0x8ac7230489e80000", nil
}

func (f forkRPC) GetStorageAt(address, slot string, block rpc.BlockNumberOrHash) (string, error) {
	if address != coreAddress || !pinned(block) {
		return "", errInvalidPool
	}
	switch slot {
	case "0x01400642568c003085ae5ed32d8d7323041c8164f71410da01564068261c57c3":
		return "0x0076eee3e9c981acf000abc7740007efde4316b832d30026c018c0000850827d", nil
	case "0x663880568b01c1ff7431671a8382357a15a5ee40f01f41e1235b20a2229fd1c6":
		if f.fault == "member" || f.fault == "blacklisted" {
			return common.HexToHash("0x1").Hex(), nil
		}
		return common.Hash{}.Hex(), nil
	}
	return "", errInvalidPool
}

func (f forkRPC) Call(tx map[string]string, block rpc.BlockNumberOrHash) (string, error) {
	if !pinned(block) {
		return "", errInvalidPool
	}
	data := tx["data"]
	if len(data) < 10 {
		return "", errInvalidPool
	}
	balance := common.HexToHash("0x3635c9adc5dea00000").Hex()
	zero := common.Hash{}.Hex()
	one := common.HexToHash("0x1").Hex()
	switch data[:10] {
	case "0xcd07045d":
		if f.fault == "version" {
			return one, nil
		}
		return common.HexToHash("0x5").Hex(), nil
	case "0x961be391":
		return common.HexToHash(cashToken).Hex(), nil
	case "0x5c975abb", "0xe9b96908", "0x73cf76f9":
		return zero, nil
	case "0x93b6ab27":
		return one, nil
	case "0xfe575a87":
		if !strings.HasSuffix(data, origin[2:]) {
			return "", errInvalidPool
		}
		if f.fault == "blacklisted" {
			return one, nil
		}
		return zero, nil
	case "0xd1bacd10":
		if f.fault == "malformed" {
			return "0x01", nil
		}
		var out hexutil.Bytes
		for _, v := range []uint64{1, 300000, 10, 0, 0, 1, 0, 12, 139494013, 650123456, 723, 774, 181, 268, 28, 253, 126, 0, 180123456, 719, 771, 228, 250, 28, 238, 118, 0} {
			word := n(v).v
			out = append(out, word.PaddedBytes(32)...)
		}
		return out.String(), nil
	case "0x2ce009bd":
		var out hexutil.Bytes
		for _, v := range []uint64{1000, 2000, 5000, 5000, 25, 4975} {
			word := n(v).v
			out = append(out, word.PaddedBytes(32)...)
		}
		return out.String(), nil
	case "0x65d27f10":
		if f.fault == "tax" {
			return zero + one[2:], nil
		}
		return zero + zero[2:], nil
	case "0x6ffc2e3e":
		return "0x" + strings.Repeat("0", 6*64), nil
	case "0xaa5f434c":
		if !strings.Contains(data, router[2:]) {
			return "", errInvalidPool
		}
		return "0x" + strings.Repeat("0", 7*64), nil
	case "0xd66bd524":
		return balance + strings.Repeat("0", 3*64) + balance[2:], nil
	case "0xe432df15":
		return "0x" + strings.Repeat("0", 4*64), nil
	case "0x70a08231":
		if tx["to"] != strings.ToLower(cashToken) || !strings.HasSuffix(data, coreAddress[2:]) {
			return "", errInvalidPool
		}
		return balance, nil
	}
	return "", errors.New("unknown selector")
}

func TestRPCSnapshot(t *testing.T) {
	for _, fault := range []string{"ok", "member", "blacklisted", "tax", "version", "reorg", "malformed"} {
		t.Run(fault, func(t *testing.T) {
			server := rpc.NewServer()
			defer server.Stop()
			require.NoError(t, server.RegisterName("eth", forkRPC{fault}))
			client := ethclient.NewClient(rpc.DialInProc(server))
			defer client.Close()
			cfg := testConfig()
			cfg.Lanes = cfg.Lanes[:1]
			l, err := NewPoolsListUpdater(cfg, ethrpc.NewWithClient(client))
			require.NoError(t, err)
			pools, _, err := l.GetNewPools(t.Context(), nil)
			if fault == "version" || fault == "reorg" {
				require.Error(t, err)
				require.Empty(t, pools)
				return
			}
			require.NoError(t, err)
			require.Len(t, pools, 1)
			p := pools[0]
			require.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves)
			p.Tokens[0].Decimals = 18
			next, err := l.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
			if fault == "malformed" {
				require.Error(t, err)
				require.Equal(t, p, next)
				return
			}
			require.NoError(t, err)
			require.Equal(t, p.Tokens, next.Tokens)
			p = next
			s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, ChainID: valueobject.ChainIDBSC})
			require.NoError(t, err)
			require.Equal(t, fault == "member", s.Extra.Whitelisted)
			require.Equal(t, fault == "tax", s.Extra.Unsupported)
			require.Equal(t, uint64(139494023), s.Extra.Snapshot.Oracle.ValidThroughBlock)
			require.Equal(t, "650123456000000000000", s.Extra.Snapshot.Oracle.Price.Dec())
			unchanged, err := l.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{BlockHeaders: map[uint64]entity.BlockHeader{p.BlockNumber + 1: {}}})
			require.Error(t, err)
			require.Equal(t, p, unchanged)
		})
	}
}
