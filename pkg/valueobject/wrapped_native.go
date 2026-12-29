package valueobject

import (
	"math/big"
	"strings"

	"github.com/holiman/uint256"
)

var (
	WETHByChainID = WrappedNativeMap // deprecated: use the correctly named WrappedNativeMap
	WrapETHLower  = WrapNativeLower  // deprecated: use the correctly named WrapNativeLower
	IsWETH        = IsWrappedNative  // deprecated: use the correctly named IsWrappedNative
)

var WrappedNativeMap = map[ChainID]string{
	ChainIDEthereum:        "0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2",
	ChainIDEthereumW:       "0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2",
	ChainIDRopsten:         "0xc778417E063141139Fce010982780140Aa0cD5Ab",
	ChainIDRinkeBy:         "0xc778417E063141139Fce010982780140Aa0cD5Ab",
	ChainIDGoerli:          "0xB4FBF271143F4FBf7B91A5ded31805e42b2208d6",
	ChainIDKovan:           "0xd0A1E359811322d97991E03f863a0C30C2cF029C",
	ChainIDBSC:             "0xbb4CdB9CBd36B01bD1cBaEBF2De08d9173bc095c",
	ChainIDOptimism:        "0x4200000000000000000000000000000000000006",
	ChainIDOptimismKovan:   "0x4200000000000000000000000000000000000006",
	ChainIDPolygon:         "0x0d500B1d8E8eF31E21C99d1Db9A6444d3ADf1270",
	ChainIDMumbai:          "0x19395624C030A11f58e820C3AeFb1f5960d9742a",
	ChainIDAvalancheCChain: "0xB31f66AA3C1e785363F0875A1B74E27b85FD66c7",
	ChainIDFantom:          "0x21be370D5312f44cB42ce377BC9b8a0cEF1A4C83",
	ChainIDCronos:          "0x5C7F8A570d578ED84E63fdFA7b1eE72dEae1AE23",
	ChainIDBitTorrent:      "0x8D193c6efa90BCFf940A98785d1Ce9D093d3DC8A",
	ChainIDVelasEVM:        "0xc579D1f3CF86749E05CD06f7ADe17856c2CE3126",
	ChainIDAurora:          "0xC9BdeEd33CD01541e1eeD10f90519d2C06Fe3feB",
	ChainIDOasisEmerald:    "0x21C718C22D52d0F3a789b752D4c2fD5908a8A733",
	ChainIDArbitrumOne:     "0x82aF49447D8a07e3bd95BD0d56f35241523fBab1",
	ChainIDArbitrumRinkeby: "0xB47e6A5f8b33b3F17603C83a0535A9dcD7E32681",
	ChainIDLinea:           "0xe5D7C2a44FfDDf6b295A15c148167daaAf5Cf34f",
	ChainIDZKSync:          "0x5AEa5775959fBC2557Cc8789bC1bf90A239D9a91",
	ChainIDLineaGoerli:     "0x2c1b868d6596a18e32e61b901e4060c872647b6c",
	ChainIDPolygonZkEVM:    "0x4f9a0e7fd2bf6067db6994cf12e4495df938e6e9",
	ChainIDBase:            "0x4200000000000000000000000000000000000006",
	ChainIDScroll:          "0x5300000000000000000000000000000000000004",
	ChainIDBlast:           "0x4300000000000000000000000000000000000004",
	ChainIDMantle:          "0x78c1b0C915c4FAA5FffA6CAbf0219DA63d7f4cb8",
	ChainIDSonic:           "0x039e2fB66102314Ce7b64Ce5Ce3E5183bc94aD38",
	ChainIDBerachain:       "0x6969696969696969696969696969696969696969",
	ChainIDRonin:           "0xe514d9DEB7966c8BE0ca922de8a064264eA6bcd4",
	ChainIDUnichain:        "0x4200000000000000000000000000000000000006",
	ChainIDHyperEVM:        "0x5555555555555555555555555555555555555555",
	ChainIDPlasma:          "0x6100E367285b01F48D07953803A2d8dCA5D19873",
	ChainIDEtherlink:       "0xc9B53AB2679f573e480d01e0f49e2B5CFB7a3EAb",
	ChainIDMonad:           "0x3bd359C1119dA7Da1D913D1C4D2B7c461115433A",
	ChainIDMegaETH:         "0x4200000000000000000000000000000000000006",
	ChainIDRise:            "0x4200000000000000000000000000000000000006",
	ChainIDRobinhood:       "0x0Bd7D308f8E1639FAb988df18A8011f41EAcAD73",
	ChainIDElysium:         "0xbA876237B0F021A6c6D852d6c26E107997cC5E81",
	ChainIDArc:             "0x3600000000000000000000000000000000000000",
	ChainIDFraxtal:         "0xfc00000000000000000000000000000000000002",
	ChainIDInk:             "0x4200000000000000000000000000000000000006",
}

// LowerWrapped returns lowercase wrapped token string
func LowerWrapped(chainID ChainID) string {
	return strings.ToLower(WrappedNativeMap[chainID])
}

// WrapNativeLower wraps, if applicable, native token to wrapped token; and then lowercase it.
func WrapNativeLower(token string, chainID ChainID) string {
	if IsNative(token) {
		return LowerWrapped(chainID)
	}
	return strings.ToLower(token)
}

func ZeroToWrappedLower(address string, chainID ChainID) string {
	if IsZero(address) {
		return LowerWrapped(chainID)
	}
	return strings.ToLower(address)
}

func WrapNativeZeroLower(token string, chainID ChainID) string {
	if IsNativeOrZero(token) {
		return LowerWrapped(chainID)
	}
	return strings.ToLower(token)
}

// UnwrapNativeLower unwraps, if applicable, wrapped token to native token; and then lowercase it.
func UnwrapNativeLower(token string, chainID ChainID) string {
	if IsWrappedNative(token, chainID) {
		token = NativeAddress
	}
	return strings.ToLower(token)
}

func IsWrappedNative(address string, chainID ChainID) bool {
	return strings.EqualFold(address, WrappedNativeMap[chainID])
}

func IsNative(address string) bool {
	return strings.EqualFold(address, NativeAddress)
}

func IsZero(address string) bool {
	return address == ZeroAddress
}

func IsNativeOrZero(address string) bool {
	return IsNative(address) || IsZero(address)
}

// arcNativeDecimalsScale is the decimals gap between Arc's native token (18 decimals) and its
// wrapped-native entry (the ERC-20 USDC interface, 6 decimals) - they share one balance rather
// than being separate 1:1 contracts like every other chain's wrapped-native token.
var (
	arcNativeDecimalsScale     = big.NewInt(1e12)
	arcNativeDecimalsScaleU256 = uint256.NewInt(1e12)
)

// WrapNativeAmount converts a native-scale amount to the wrapped-native address's decimals.
// A no-op on every chain except Arc, where native and its wrapped-native entry share a balance
// at different decimals; on every other chain wrapped-native matches native's decimals 1:1.
// nil amount is returned as-is.
func WrapNativeAmount(chainID ChainID, amount *big.Int) *big.Int {
	if chainID != ChainIDArc || amount == nil {
		return amount
	}
	return new(big.Int).Quo(amount, arcNativeDecimalsScale)
}

// WrapNativeAmt is WrapNativeAmount for uint256: it rescales amount in place.
func WrapNativeAmt(chainID ChainID, amount *uint256.Int) *uint256.Int {
	if chainID != ChainIDArc || amount == nil {
		return amount
	}
	return amount.Div(amount, arcNativeDecimalsScaleU256)
}

// UnwrapNativeAmount converts a wrapped-native-scale amount back to native's decimals.
// The inverse of WrapNativeAmount.
func UnwrapNativeAmount(chainID ChainID, amount *big.Int) *big.Int {
	if chainID != ChainIDArc || amount == nil {
		return amount
	}
	return new(big.Int).Mul(amount, arcNativeDecimalsScale)
}
