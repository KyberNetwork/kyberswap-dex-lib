package pancakev2

import (
	"context"
	"fmt"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	if param.Cfg == nil || param.Cfg.ChainID != valueobject.ChainIDBSC ||
		param.RpcClient == nil || param.BlockNumber == nil || param.BlockNumber.Sign() <= 0 ||
		param.Pool == nil || len(param.Pool.Tokens) != 2 ||
		uniswapv4.PoolManagerOf(param.Pool, param.Cfg.ChainID) != uniswapv4.PoolManager[param.Cfg.ChainID] {
		return nil, ErrInvalidState
	}

	hook := hexutil.Encode(param.HookAddress[:])
	poolID := common.HexToHash(param.Pool.Address)
	request := func() *ethrpc.Request {
		return param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
			SetOverrides(param.Overrides)
	}

	// resolveHookState has already copied the pinned v4 slot0's packed directional fees.
	var shell struct {
		Fees uint64 `json:"pF"`
	}
	if err := json.Unmarshal([]byte(param.Pool.Extra), &shell); err != nil {
		return nil, fmt.Errorf("pancake-v2: read v4 slot0 fees: %w", err)
	}
	packedFee := uint32(shell.Fees & 0xffffff)

	var (
		extra      Extra
		feePips    *big.Int
		pairFeeNum uint16
		jar        common.Address
	)
	req := request().
		AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "poolIdToExternalPair", Params: []any{poolID},
		}, []any{&extra.Pair}).
		AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "feePips",
		}, []any{&feePips}).
		AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "pairFeeNumerator",
		}, []any{&pairFeeNum})
	if packedFee != 0 {
		req.AddCall(&ethrpc.Call{ABI: hookABI, Target: hook, Method: "tokenJar"}, []any{&jar})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, fmt.Errorf("pancake-v2: read hook config: %w", err)
	}
	if extra.Pair == (common.Address{}) || feePips == nil || feePips.Sign() < 0 ||
		feePips.Uint64() > maxAuthorFeePips || pairFeeNum == 0 || pairFeeNum > pairFeeDenominator {
		return nil, ErrInvalidState
	}
	extra.FeePips = uint32(feePips.Uint64())
	extra.PairFeeNumerator = pairFeeNum

	if packedFee != 0 && jar == (common.Address{}) {
		// The hook's quote polls for a jar if none is cached. eth_call discards the write.
		if _, err := request().AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "pollTokenJar",
		}, []any{&jar}).Call(); err != nil {
			return nil, fmt.Errorf("pancake-v2: poll token jar: %w", err)
		}
	}
	if jar != (common.Address{}) {
		extra.ProtocolFee = [2]uint32{
			(packedFee & 0xfff) * protocolFeeMultiplier,
			(packedFee >> 12) * protocolFeeMultiplier,
		}
	}

	pair := hexutil.Encode(extra.Pair[:])
	var (
		tokens   [2]common.Address
		reserves struct {
			Reserve0           *big.Int
			Reserve1           *big.Int
			BlockTimestampLast uint32
		}
	)
	pairReq := request()
	for i, method := range []string{"token0", "token1"} {
		if param.Pool.Tokens[i] == nil || !common.IsHexAddress(param.Pool.Tokens[i].Address) {
			return nil, ErrInvalidState
		}
		pairReq.AddCall(&ethrpc.Call{ABI: pairABI, Target: pair, Method: method}, []any{&tokens[i]})
	}
	pairReq.AddCall(&ethrpc.Call{ABI: pairABI, Target: pair, Method: "getReserves"}, []any{&reserves})
	if _, err := pairReq.Aggregate(); err != nil {
		return nil, fmt.Errorf("pancake-v2: read backing pair: %w", err)
	}
	if reserves.Reserve0 == nil || reserves.Reserve1 == nil ||
		reserves.Reserve0.Sign() < 0 || reserves.Reserve1.Sign() < 0 ||
		reserves.Reserve0.BitLen() > 112 || reserves.Reserve1.BitLen() > 112 {
		return nil, ErrInvalidState
	}
	for i, reserve := range [2]*big.Int{reserves.Reserve0, reserves.Reserve1} {
		if tokens[i] == (common.Address{}) || tokens[i] != common.HexToAddress(param.Pool.Tokens[i].Address) {
			return nil, ErrInvalidState
		}
		extra.State.Reserves[i].SetFromBig(reserve)
	}

	h.Extra = extra
	return json.Marshal(&extra)
}
