package oortprop

import (
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	dexabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

// PairPool 1590d50 getters and events, plus historical ae26ed4 events.
var (
	//go:embed abi/IPairPool.json
	pairJSON []byte
	//go:embed abi/PairOracle.json
	oracleJSON []byte
	pairABI    = dexabi.MustParseABI(pairJSON)
	oracleABI  = dexabi.MustParseABI(oracleJSON)
)

type words []uint256.Int

func (w words) address(i int) common.Address { return common.Address(w[i].Bytes20()) }

func (w words) curveParameters() CurveParameters {
	return CurveParameters{w[0].Uint64(), w[1].Uint64(), w[2].Uint64(), w[3].Uint64()}
}

// All pricing fields are static ABI words. Check the declared widths before
// narrowing (including non-native uint40, uint48 and uint112).
func decodeWords(args abi.Arguments, data []byte) (words, error) {
	if len(args) != len(data)/32 || len(data)%32 != 0 {
		return nil, errInvalidSnapshot
	}
	out := make(words, len(args))
	for i, arg := range args {
		out[i].SetBytes32(data[i*32 : (i+1)*32])
		bits := arg.Type.Size
		switch arg.Type.T {
		case abi.BoolTy:
			bits = 1
		case abi.AddressTy:
			bits = 160
		case abi.UintTy, abi.IntTy:
		default:
			return nil, errInvalidSnapshot
		}
		if out[i].BitLen() > bits {
			return nil, errInvalidSnapshot
		}
	}
	return out, nil
}
