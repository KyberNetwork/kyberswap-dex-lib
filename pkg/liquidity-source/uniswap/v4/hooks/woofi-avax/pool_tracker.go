package woofiavax

import (
	"context"
	"fmt"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	woofiv21 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/woofi-v21"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	if param == nil || param.Cfg == nil || param.Cfg.ChainID != valueobject.ChainIDAvalancheCChain ||
		param.RpcClient == nil || param.BlockNumber == nil || param.BlockNumber.Sign() <= 0 ||
		param.Pool == nil || len(param.Pool.Tokens) != 2 ||
		uniswapv4.PoolManagerOf(param.Pool, param.Cfg.ChainID) != uniswapv4.PoolManager[param.Cfg.ChainID] {
		return nil, ErrInvalidState
	}

	// WooPPV2Aggregator strictly rejects native AVAX (address(0)) and operates on ERC-20 WAVAX instead.
	// Reject any pool marked native in StaticExtra even if its wrapped address matches WAVAX.
	if param.Pool.StaticExtra != "" {
		var staticExtra uniswapv4.StaticExtra
		if err := json.Unmarshal([]byte(param.Pool.StaticExtra), &staticExtra); err != nil {
			return nil, fmt.Errorf("woofi-avax: read static extra: %w", err)
		}
		if staticExtra.IsNative[0] || staticExtra.IsNative[1] {
			return nil, ErrNativeCurrencyNotAllowed
		}
	}

	var pairAddrs [2]common.Address
	for i := range 2 {
		if param.Pool.Tokens[i] == nil || !common.IsHexAddress(param.Pool.Tokens[i].Address) ||
			param.Pool.Tokens[i].Decimals > maxTokenDecimals {
			return nil, ErrInvalidState
		}
		addr := common.HexToAddress(param.Pool.Tokens[i].Address)
		if addr == (common.Address{}) {
			return nil, ErrNativeCurrencyNotAllowed
		}
		pairAddrs[i] = addr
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
		return nil, fmt.Errorf("woofi-avax: read v4 slot0 fees: %w", err)
	}
	packedFee := uint32(shell.Fees & 0xffffff)

	var (
		extra   Extra
		feePips *big.Int
		jar     common.Address
		pair    struct {
			Token0 common.Address
			Token1 common.Address
		}
	)
	req := request().
		AddCall(&ethrpc.Call{ABI: hookABI, Target: hook, Method: "wooPP"}, []any{&extra.WooPP}).
		AddCall(&ethrpc.Call{ABI: hookABI, Target: hook, Method: "feePips"}, []any{&feePips}).
		AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "poolTokens", Params: []any{poolID},
		}, []any{&pair})
	if packedFee != 0 {
		req.AddCall(&ethrpc.Call{ABI: hookABI, Target: hook, Method: "tokenJar"}, []any{&jar})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, fmt.Errorf("woofi-avax: read hook config: %w", err)
	}
	if extra.WooPP == (common.Address{}) || feePips == nil || !feePips.IsUint64() ||
		feePips.Uint64() > maxAuthorFeePips ||
		pair.Token0 == (common.Address{}) || pair.Token1 == (common.Address{}) ||
		pair.Token0 != pairAddrs[0] || pair.Token1 != pairAddrs[1] {
		return nil, ErrInvalidState
	}
	extra.FeePips = uint32(feePips.Uint64())

	if packedFee != 0 && jar == (common.Address{}) {
		// The hook's quote polls for a jar if none is cached. eth_call discards the write.
		if _, err := request().AddCall(&ethrpc.Call{
			ABI: hookABI, Target: hook, Method: "pollTokenJar",
		}, []any{&jar}).Call(); err != nil {
			return nil, fmt.Errorf("woofi-avax: poll token jar: %w", err)
		}
	}
	if jar != (common.Address{}) {
		extra.ProtocolFee = [2]uint32{
			(packedFee & 0xfff) * protocolFeeMultiplier,
			(packedFee >> 12) * protocolFeeMultiplier,
		}
	}

	type rawTokenInfo struct {
		Reserve         *big.Int
		FeeRate         uint16
		MaxGamma        *big.Int
		MaxNotionalSwap *big.Int
		CapBal          *big.Int
	}

	wooPPAddr := hexutil.Encode(extra.WooPP[:])
	var (
		isPaused   bool
		quoteToken common.Address
		wooracle   common.Address
		tokenInfos [3]rawTokenInfo
		balances   [3]*big.Int
	)
	wooReq := request().
		AddCall(&ethrpc.Call{ABI: woofiv21.WooPPV2ABI, Target: wooPPAddr, Method: "paused"}, []any{&isPaused}).
		AddCall(&ethrpc.Call{ABI: woofiv21.WooPPV2ABI, Target: wooPPAddr, Method: "quoteToken"}, []any{&quoteToken}).
		AddCall(&ethrpc.Call{ABI: woofiv21.WooPPV2ABI, Target: wooPPAddr, Method: "wooracle"}, []any{&wooracle})
	for i := range 2 {
		wooReq.
			AddCall(&ethrpc.Call{
				ABI: woofiv21.WooPPV2ABI, Target: wooPPAddr, Method: "tokenInfos", Params: []any{pairAddrs[i]},
			}, []any{&tokenInfos[i]}).
			AddCall(&ethrpc.Call{
				ABI: wooPPABI, Target: wooPPAddr, Method: "balance", Params: []any{pairAddrs[i]},
			}, []any{&balances[i]})
	}
	if _, err := wooReq.Aggregate(); err != nil {
		return nil, fmt.Errorf("woofi-avax: read WooPPV2 state: %w", err)
	}
	if isPaused {
		extra.Paused = true
		h.Extra = extra
		return json.Marshal(&extra)
	}
	if quoteToken == (common.Address{}) || wooracle == (common.Address{}) {
		return nil, ErrInvalidState
	}

	var addrs []common.Address
	switch quoteToken {
	case pairAddrs[0]:
		extra.QuoteIdx = 0
		addrs = []common.Address{pairAddrs[0], pairAddrs[1]}
	case pairAddrs[1]:
		extra.QuoteIdx = 1
		addrs = []common.Address{pairAddrs[0], pairAddrs[1]}
	default:
		extra.QuoteIdx = 2
		addrs = []common.Address{pairAddrs[0], pairAddrs[1], quoteToken}
	}

	type rawWoState struct {
		Price      *big.Int
		Spread     uint64
		Coeff      uint64
		WoFeasible bool
	}
	type rawClOracle struct {
		Oracle       common.Address
		Decimal      uint8
		CloPreferred bool
	}

	wooracleAddr := hexutil.Encode(wooracle[:])
	var (
		oraclePaused  bool
		timestamp     *big.Int
		staleDuration *big.Int
		bound         uint64
		woStates      [3]struct{ rawWoState }
		priceDecimals [3]uint8
		clOracles     [3]rawClOracle
		quoteDecimals uint8
	)
	oracleReq := request().
		// Index 0: WooracleV2_2 on Avalanche has no public paused() (reverts with !Admin), so index 0 is optional.
		AddCall(&ethrpc.Call{ABI: woofiv21.WooracleV2ABI, Target: wooracleAddr, Method: "paused"}, []any{&oraclePaused}).
		AddCall(&ethrpc.Call{ABI: woofiv21.WooracleV2ABI, Target: wooracleAddr, Method: "timestamp"}, []any{&timestamp}).
		AddCall(&ethrpc.Call{ABI: woofiv21.WooracleV2ABI, Target: wooracleAddr, Method: "staleDuration"}, []any{&staleDuration}).
		AddCall(&ethrpc.Call{ABI: woofiv21.WooracleV2ABI, Target: wooracleAddr, Method: "bound"}, []any{&bound})
	for i, addr := range addrs {
		oracleReq.
			AddCall(&ethrpc.Call{
				ABI: woofiv21.WooracleV2ABI, Target: wooracleAddr, Method: "woState", Params: []any{addr},
			}, []any{&woStates[i]}).
			AddCall(&ethrpc.Call{
				ABI: woofiv21.WooracleV2ABI, Target: wooracleAddr, Method: "decimals", Params: []any{addr},
			}, []any{&priceDecimals[i]}).
			AddCall(&ethrpc.Call{
				ABI: woofiv21.WooracleV2ABI, Target: wooracleAddr, Method: "clOracles", Params: []any{addr},
			}, []any{&clOracles[i]})
	}
	if extra.QuoteIdx == 2 {
		oracleReq.
			AddCall(&ethrpc.Call{
				ABI: woofiv21.WooPPV2ABI, Target: wooPPAddr, Method: "tokenInfos", Params: []any{quoteToken},
			}, []any{&tokenInfos[2]}).
			AddCall(&ethrpc.Call{
				ABI: wooPPABI, Target: wooPPAddr, Method: "balance", Params: []any{quoteToken},
			}, []any{&balances[2]}).
			AddCall(&ethrpc.Call{
				ABI: woofiv21.Erc20ABI, Target: hexutil.Encode(quoteToken[:]), Method: "decimals",
			}, []any{&quoteDecimals})
	}
	oracleRes, err := oracleReq.TryBlockAndAggregate()
	if err != nil {
		return nil, fmt.Errorf("woofi-avax: read Wooracle state: %w", err)
	}
	if len(oracleRes.Result) < 4 {
		return nil, ErrInvalidState
	}
	for i := 1; i < len(oracleRes.Result); i++ {
		if !oracleRes.Result[i] {
			return nil, fmt.Errorf("woofi-avax: Wooracle/quote call %d reverted", i)
		}
	}
	if oraclePaused && oracleRes.Result[0] {
		extra.OraclePaused = true
		h.Extra = extra
		return json.Marshal(&extra)
	}
	if timestamp == nil || !timestamp.IsInt64() || timestamp.Sign() < 0 ||
		staleDuration == nil || !staleDuration.IsInt64() || staleDuration.Sign() < 0 {
		return nil, ErrInvalidState
	}
	extra.Timestamp = timestamp.Int64()
	extra.StaleDuration = staleDuration.Int64()
	extra.Bound = bound

	type rawRoundData struct {
		RoundId         *big.Int `abi:"roundId"`
		Answer          *big.Int `abi:"answer"`
		StartedAt       *big.Int `abi:"startedAt"`
		UpdatedAt       *big.Int `abi:"updatedAt"`
		AnsweredInRound *big.Int `abi:"answeredInRound"`
	}
	var (
		rounds    [3]rawRoundData
		cloIdxMap []int
	)
	cloReq := request()
	for i := range addrs {
		if clOracles[i].Oracle != (common.Address{}) {
			cloIdxMap = append(cloIdxMap, i)
			cloReq.AddCall(&ethrpc.Call{
				ABI:    woofiv21.CloracleABI,
				Target: hexutil.Encode(clOracles[i].Oracle[:]),
				Method: "latestRoundData",
			}, []any{&rounds[i]})
		}
	}
	var cloOk [3]bool
	if len(cloIdxMap) > 0 {
		cloRes, err := cloReq.TryBlockAndAggregate()
		if err != nil {
			return nil, fmt.Errorf("woofi-avax: read Chainlink oracles: %w", err)
		}
		for pos, idx := range cloIdxMap {
			if pos < len(cloRes.Result) && cloRes.Result[pos] {
				cloOk[idx] = true
			}
		}
	}

	decimals := [3]uint8{
		param.Pool.Tokens[0].Decimals,
		param.Pool.Tokens[1].Decimals,
		quoteDecimals,
	}
	if extra.QuoteIdx == 2 && quoteDecimals > maxTokenDecimals {
		return nil, ErrInvalidState
	}

	for i := range addrs {
		if priceDecimals[i] > maxPriceDecimals {
			return nil, ErrInvalidState
		}
		ti := tokenInfos[i]
		if ti.Reserve == nil || ti.MaxGamma == nil || ti.MaxNotionalSwap == nil || ti.CapBal == nil ||
			balances[i] == nil || woStates[i].Price == nil {
			return nil, ErrInvalidState
		}
		var ts tokenState
		if ts.Reserve.SetFromBig(ti.Reserve) ||
			ts.Balance.SetFromBig(balances[i]) ||
			ts.MaxGamma.SetFromBig(ti.MaxGamma) ||
			ts.MaxNotionalSwap.SetFromBig(ti.MaxNotionalSwap) ||
			ts.CapBal.SetFromBig(ti.CapBal) {
			return nil, ErrInvalidState
		}
		ts.FeeRate = ti.FeeRate
		ts.Decimals = decimals[i]
		extra.State.Tokens[i] = ts

		var os oracleState
		if os.Price.SetFromBig(woStates[i].Price) {
			return nil, ErrInvalidState
		}
		os.Spread = woStates[i].Spread
		os.Coeff = woStates[i].Coeff
		os.WoFeasible = woStates[i].WoFeasible
		os.PriceDec = priceDecimals[i]
		os.CloPreferred = clOracles[i].CloPreferred
		if cloOk[i] && rounds[i].Answer != nil && rounds[i].Answer.Sign() > 0 {
			if !os.CloAnswer.SetFromBig(rounds[i].Answer) {
				os.HasClo = true
			}
		}
		extra.State.Oracle[i] = os
	}

	h.Extra = extra
	return json.Marshal(&extra)
}
