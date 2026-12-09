package angletransmuter

import (
	"errors"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType        = "angle-transmuter"
	defaultReserve = "100000000000000000000000000"

	defaultMintGas int64 = 400000
	defaultBurnGas int64 = 450000
)

var oracleTypeMapping = map[valueobject.Exchange]map[uint8]OracleReadType{
	valueobject.ExchangeParallelParallelizer: {
		0: CHAINLINK_FEEDS,
		1: EXTERNAL,
		2: NO_ORACLE,
		3: STABLE,
		4: WSTETH,
		5: CBETH,
		6: RETH,
		7: SFRXETH,
		8: MAX,
		9: MORPHO_ORACLE,
	},
}

func convertOracleType(exchange valueobject.Exchange, e uint8) OracleReadType {
	if mapping, ok := oracleTypeMapping[exchange]; ok {
		if oracleType, exists := mapping[e]; exists {
			return oracleType
		}
	}

	return OracleReadType(e)
}

func shouldCheckHardCaps(exchange string) bool {
	switch exchange {
	case valueobject.ExchangeParallelParallelizer:
		return true
	default:
		return false
	}
}

var (
	ErrInvalidToken                 = errors.New("invalid token")
	ErrInvalidAmountIn              = errors.New("invalid amount in")
	ErrInsufficientBalance          = errors.New("insufficient balance")
	ErrInvalidOracle                = errors.New("invalid oracle compared to oracle type")
	ErrUnimplemented                = errors.New("unimplemented")
	ErrInvalidSwap                  = errors.New("invalid swap")
	ErrMulOverflow                  = errors.New("MUL_OVERFLOW")
	ErrMintPaused                   = errors.New("mint paused")
	ErrBurnPaused                   = errors.New("burn paused")
	ErrUnsupportedBurnCollateral    = errors.New("unsupported burn collateral")
	ErrInsufficientStablecoinIssued = errors.New("insufficient stablecoin issued")
	ErrCannotBurnAllStableIssued    = errors.New("cannot burn all stable issued")
	ErrInvalidChainlinkRate         = errors.New("InvalidChainlinkRate")
	ErrNotWhitelisted               = errors.New("NotWhitelisted")
	ErrStalePrice                   = errors.New("StalePrice")
	ErrInvalidRate                  = errors.New("InvalidRate")
)

var PythArgument = abi.Arguments{
	{Name: "pyth", Type: Address},
	{Name: "feedIds", Type: Bytes32Arr},
	{Name: "stalePeriods", Type: Uint32Arr},
	{Name: "isMultiplied", Type: Uint8Arr},
	{Name: "quoteType", Type: Uint8},
}

var ChainlinkArgument = abi.Arguments{
	{Name: "circuitChainlink", Type: AddressArr},
	{Name: "stalePeriods", Type: Uint32Arr},
	{Name: "circuitChainIsMultiplied", Type: Uint8Arr},
	{Name: "chainlinkDecimals", Type: Uint8Arr},
	{Name: "quoteType", Type: Uint8},
}

var HyperparametersArgument = abi.Arguments{
	{Name: "userDeviation", Type: Int128},
	{Name: "burnRatioDeviation", Type: Int128},
}

var MaxArgument = abi.Arguments{
	{Name: "maxValue", Type: Uint256},
}

var MorphoArgument = abi.Arguments{
	{Name: "oracle", Type: Address},
	{Name: "normalizationFactor", Type: Uint256},
}

// Both diamond families pack ts.normalizedStables (low 128 bits) | ts.normalizer (high 128 bits)
// at storage position + 1, but at different positions: Parallel's ParallelizerStorage sits at
// keccak256("diamond.standard.parallelizer.storage")-1, Angle's TransmuterStorage at
// keccak256("diamond.standard.transmuter.storage")-1 (each family's Constants.sol). The tracker
// reads both slots and keeps whichever holds a nonzero normalizer, so every deployment follows
// the storage its own facet code reads.
var (
	parallelizerNormalizedStateSlot = common.HexToHash("0x4b2dd303f68b99d244b702089c802b6e9ea1b5d4ef61fd436d6c41abb1178c76")
	angleNormalizedStateSlot        = common.HexToHash("0xc1f2f38dde3351ac0a64934139e816326caa800303a1235dc53707d0de05d8be")
)

// storageReaderRuntime: SLOAD the slots given as the two calldata arguments and return both
// words. Set as a code override on the transmuter it rides the oracle multicall (which makes no
// other call to the transmuter) without an extra RPC round trip.
var storageReaderRuntime = common.FromHex("600435546000526024355460205260406000f3")

var storageReaderABI = lo.Must(abi.JSON(strings.NewReader(
	`[{"inputs":[{"type":"bytes32"},{"type":"bytes32"}],"name":"extsload","outputs":[{"type":"bytes32[2]"}],"stateMutability":"view","type":"function"}]`)))
