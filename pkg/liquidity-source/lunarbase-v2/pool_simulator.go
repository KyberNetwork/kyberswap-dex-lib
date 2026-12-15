package lunarbasev2

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	_ = pool.RegisterFactory(DexType, NewPoolSimulator)
	_ = pool.RegisterUseSwapLimit(DexType)
)

type PoolSimulator struct {
	pool.Pool
	StaticExtra StaticExtra
	Extra       Extra
}

type SwapInfo struct {
	lane   string
	buy    bool
	before Snapshot
	fill   fill
}

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	p := params.EntityPool
	var e Extra
	var m StaticExtra
	if err := json.Unmarshal([]byte(p.Extra), &e); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(p.StaticExtra), &m); err != nil {
		return nil, err
	}
	if params.ChainID != valueobject.ChainIDBSC || p.Address != m.id() || !validAddress(m.Core) || !validAddress(m.Base) || !validAddress(m.Cash) ||
		!validAddress(e.Router) || !validAddress(e.Origin) || len(e.BlockHash) != 66 || common.HexToHash(e.BlockHash) == (common.Hash{}) ||
		e.Timestamp == 0 || p.BlockNumber == 0 || len(p.Tokens) != 2 || p.Tokens[0] == nil || p.Tokens[1] == nil || len(p.Reserves) != 2 ||
		p.Tokens[0].Address != m.token() || p.Tokens[1].Address != m.Cash || m.token() == m.Cash {
		return nil, errInvalidPool
	}
	if params.Opts.StaleCheck && p.BlockNumber > e.Snapshot.Oracle.ValidThroughBlock {
		return nil, errUnavailable
	}
	r, err := e.Snapshot.reserves(e.Timestamp)
	if err != nil {
		return nil, err
	}
	if p.Reserves[0] != r[0].Dec() || p.Reserves[1] != r[1].Dec() {
		return nil, errInvalidPool
	}
	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address: p.Address, Exchange: p.Exchange, Type: p.Type, Tokens: []string{m.token(), m.Cash},
			Reserves: []*big.Int{r[0].ToBig(), r[1].ToBig()}, BlockNumber: p.BlockNumber,
		}},
		StaticExtra: m, Extra: e,
	}, nil
}

func (s *PoolSimulator) quote(in, out string, amount *big.Int, exactIn bool, limit pool.SwapLimit) (SwapInfo, error) {
	if !s.Extra.Enabled || s.Extra.Unsupported || amount == nil || amount.Sign() <= 0 || amount.BitLen() > 128 ||
		in == out || s.GetTokenIndex(in) < 0 || s.GetTokenIndex(out) < 0 {
		return SwapInfo{}, errUnavailable
	}
	state, ok := s.withInventory(limit)
	if !ok {
		return SwapInfo{}, errUnavailable
	}
	buy := in == s.StaticExtra.Cash
	f, err := simulate(state, s.Extra.Timestamp, s.Info.BlockNumber, s.Extra.Whitelisted, buy, exactIn, *uint256.MustFromBig(amount))
	if err != nil {
		return SwapInfo{}, err
	}
	return SwapInfo{s.Info.Address, buy, state, f}, nil
}

func (f *fill) fee(token string) *pool.TokenAmount {
	var total uint256.Int
	return &pool.TokenAmount{Token: token, Amount: total.Add(&f.Treasury, &f.Partner).ToBig()}
}

func (s *PoolSimulator) CalcAmountOut(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	info, err := s.quote(p.TokenAmountIn.Token, p.TokenOut, p.TokenAmountIn.Amount, true, p.Limit)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: p.TokenOut, Amount: info.fill.Out.ToBig()},
		Fee:            info.fill.fee(p.TokenOut), Gas: defaultGas, SwapInfo: info,
	}, nil
}

func (s *PoolSimulator) CalcAmountIn(p pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	info, err := s.quote(p.TokenIn, p.TokenAmountOut.Token, p.TokenAmountOut.Amount, false, p.Limit)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: p.TokenIn, Amount: info.fill.In.ToBig()},
		Fee:           info.fill.fee(p.TokenAmountOut.Token), Gas: defaultGas, SwapInfo: info,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	clone := *s
	clone.Info.Reserves = []*big.Int{new(big.Int).Set(s.Info.Reserves[0]), new(big.Int).Set(s.Info.Reserves[1])}
	return &clone
}

func (s *PoolSimulator) UpdateBalance(p pool.UpdateBalanceParams) {
	info, ok := p.SwapInfo.(SwapInfo)
	in, out := p.TokenAmountIn.Token, p.TokenAmountOut.Token
	if !ok || info.lane != s.Info.Address || in == out || s.GetTokenIndex(in) < 0 || s.GetTokenIndex(out) < 0 || info.buy != (in == s.StaticExtra.Cash) {
		return
	}
	current, ok := s.withInventory(p.SwapLimit)
	if !ok || current != info.before {
		return
	}
	next := info.fill.Next
	r, err := next.reserves(s.Extra.Timestamp)
	if err != nil || !s.updateInventory(p.SwapLimit, &info) {
		return
	}
	s.Extra.Snapshot = next
	s.Info.Reserves = []*big.Int{r[0].ToBig(), r[1].ToBig()}
}

func (s *PoolSimulator) GetMetaInfo(in, out string) any {
	m := s.StaticExtra
	a, b := m.Base, m.Cash
	if in == m.Cash {
		a, b = b, a
	}
	return PoolMeta{
		Core: m.Core, LaneID: m.LaneID, AssetIn: a, AssetOut: b, Router: s.Extra.Router, Origin: s.Extra.Origin,
		ApprovalAddress: s.GetApprovalAddress(in, out), BlockNumber: s.Info.BlockNumber,
		BlockHash: s.Extra.BlockHash, ValidThroughBlock: s.Extra.Snapshot.Oracle.ValidThroughBlock,
	}
}

func (s *PoolSimulator) GetApprovalAddress(in, _ string) string {
	if valueobject.IsNative(s.StaticExtra.Base) && in == s.Info.Tokens[0] {
		return ""
	}
	return s.StaticExtra.Core
}
func (s *PoolSimulator) SwapReceiveNativeIn(in, _ string, _ valueobject.ChainID) bool {
	return valueobject.IsNative(s.StaticExtra.Base) && in == s.Info.Tokens[0]
}
func (s *PoolSimulator) SwapReturnNativeOut(_, out string, _ valueobject.ChainID) bool {
	return valueobject.IsNative(s.StaticExtra.Base) && out == s.Info.Tokens[0]
}
