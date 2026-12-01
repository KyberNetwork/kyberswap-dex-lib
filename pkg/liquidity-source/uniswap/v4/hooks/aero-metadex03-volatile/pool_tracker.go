package aerometadex03volatile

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
	if param.Cfg == nil || param.Cfg.ChainID != valueobject.ChainIDBase ||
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
		return nil, fmt.Errorf("aero-metadex03-volatile: read v4 slot0 fees: %w", err)
	}
	packedFee := uint32(shell.Fees & 0xffffff)

	var (
		extra   Extra
		feePips *big.Int
		jar     common.Address
	)
	req := request().
		AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "poolIdToExternalPool", Params: []any{poolID},
		}, []any{&extra.Pool}).
		AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "feePips",
		}, []any{&feePips})
	if packedFee != 0 {
		req.AddCall(&ethrpc.Call{ABI: hookABI, Target: hook, Method: "tokenJar"}, []any{&jar})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, fmt.Errorf("aero-metadex03-volatile: read hook config: %w", err)
	}
	if extra.Pool == (common.Address{}) || feePips == nil || feePips.Sign() < 0 ||
		feePips.Uint64() > maxAuthorFeePips {
		return nil, ErrInvalidState
	}
	extra.FeePips = uint32(feePips.Uint64())

	if packedFee != 0 && jar == (common.Address{}) {
		// The hook's quote polls for a jar if none is cached. eth_call discards the write.
		if _, err := request().AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "pollTokenJar",
		}, []any{&jar}).Call(); err != nil {
			return nil, fmt.Errorf("aero-metadex03-volatile: poll token jar: %w", err)
		}
	}
	if jar != (common.Address{}) {
		extra.ProtocolFee = [2]uint32{
			(packedFee & 0xfff) * protocolFeeMultiplier,
			(packedFee >> 12) * protocolFeeMultiplier,
		}
	}

	poolAddr := hexutil.Encode(extra.Pool[:])
	var (
		tokens   [2]common.Address
		factory  common.Address
		reserves struct {
			Reserve0           *big.Int
			Reserve1           *big.Int
			BlockTimestampLast *big.Int
		}
	)
	poolReq := request()
	for i, method := range []string{"token0", "token1"} {
		if param.Pool.Tokens[i] == nil || !common.IsHexAddress(param.Pool.Tokens[i].Address) {
			return nil, ErrInvalidState
		}
		poolReq.AddCall(&ethrpc.Call{ABI: poolABI, Target: poolAddr, Method: method}, []any{&tokens[i]})
	}
	poolReq.
		AddCall(&ethrpc.Call{ABI: poolABI, Target: poolAddr, Method: "factory"}, []any{&factory}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: poolAddr, Method: "getReserves"}, []any{&reserves})
	if _, err := poolReq.Aggregate(); err != nil {
		return nil, fmt.Errorf("aero-metadex03-volatile: read backing pool: %w", err)
	}
	if factory == (common.Address{}) ||
		reserves.Reserve0 == nil || reserves.Reserve1 == nil ||
		reserves.Reserve0.Sign() < 0 || reserves.Reserve1.Sign() < 0 {
		return nil, ErrInvalidState
	}
	for i, reserve := range [2]*big.Int{reserves.Reserve0, reserves.Reserve1} {
		if tokens[i] == (common.Address{}) || tokens[i] != common.HexToAddress(param.Pool.Tokens[i].Address) {
			return nil, ErrInvalidState
		}
		if extra.State.Reserves[i].SetFromBig(reserve) {
			return nil, ErrInvalidState
		}
	}

	type feeResp struct {
		Fee    *big.Int
		MevFee *big.Int
		Toxic  bool
	}
	var fees [2]feeResp
	factoryAddr := hexutil.Encode(factory[:])
	one := big.NewInt(1)
	zero := big.NewInt(0)
	if _, err := request().
		AddCall(&ethrpc.Call{
			ABI: factoryABI, Target: factoryAddr, Method: "getFee",
			Params: []any{extra.Pool, param.HookAddress, one, zero, reserves.Reserve0, reserves.Reserve1},
		}, []any{&fees[0]}).
		AddCall(&ethrpc.Call{
			ABI: factoryABI, Target: factoryAddr, Method: "getFee",
			Params: []any{extra.Pool, param.HookAddress, zero, one, reserves.Reserve0, reserves.Reserve1},
		}, []any{&fees[1]}).
		Aggregate(); err != nil {
		return nil, fmt.Errorf("aero-metadex03-volatile: read factory fee: %w", err)
	}
	for i := range fees {
		if fees[i].Fee == nil || fees[i].Fee.Sign() < 0 || !fees[i].Fee.IsUint64() ||
			fees[i].Fee.Uint64() >= poolFeeDenominator {
			return nil, ErrInvalidState
		}
		extra.PoolFeeBps[i] = uint16(fees[i].Fee.Uint64())
	}

	h.Extra = extra
	return json.Marshal(&extra)
}
